package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/gavv/httpexpect/v2"
	"github.com/reearth/reearth-marketplace/server/internal/app"
	"github.com/reearth/reearth-marketplace/server/internal/usecase/interactor"
	"github.com/reearth/reearth-marketplace/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-marketplace/server/pkg/id"
	"github.com/reearth/reearth-marketplace/server/pkg/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const pluginID = "testplugin"

var signedInMutations = map[string]string{
	"updateMe":           `mutation { updateMe(input: { displayName: "changed" }) { me { id } } }`,
	"parsePlugin":        `mutation { parsePlugin(input: { repo: "reearth/plugin-example@v1", core: false }) { plugin { id } } }`,
	"createPlugin":       `mutation { createPlugin(input: { repo: "reearth/plugin-example@v1", core: false }) { plugin { id } } }`,
	"likePlugin":         `mutation { likePlugin(input: { pluginId: "testplugin" }) { plugin { id } } }`,
	"unlikePlugin":       `mutation { unlikePlugin(input: { pluginId: "testplugin" }) { plugin { id } } }`,
	"createOrganization": `mutation { createOrganization(input: { name: "changed" }) { organization { id } } }`,
	"updatePlugin":       `mutation { updatePlugin(input: { pluginId: "testplugin", active: false }) { plugin { id } } }`,
	"updateVersion":      `mutation { updateVersion(input: { pluginId: "testplugin", version: "1.0.1", description: "changed" }) { version { version } } }`,
}

func readOperationPolicy(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile("../internal/app/testdata/operation_policy.snapshot.json")
	require.NoError(t, err)
	var policy map[string]string
	require.NoError(t, json.Unmarshal(b, &policy))
	return policy
}

func postGraphQL(e *httpexpect.Expect, query string, userID *id.UserID) *httpexpect.Object {
	req := e.POST("/api/graphql").WithJSON(GraphQLRequest{Query: query})
	if userID != nil {
		req = req.WithHeader("X-Reearth-Debug-User", userID.String())
	}
	return req.Expect().Status(http.StatusOK).JSON().Object()
}

func firstErrorMessage(o *httpexpect.Object) string {
	return o.Value("errors").Array().Value(0).Object().Value("message").String().Raw()
}

func TestOperationPolicy_SignedInMutationsHaveRequests(t *testing.T) {
	for op, class := range readOperationPolicy(t) {
		name, ok := strings.CutPrefix(op, "Mutation.")
		if !ok || (class != "signed-in" && class != "owner") {
			continue
		}
		assert.Contains(t, signedInMutations, name, "%s is %s but has no request in signedInMutations", op, class)
	}
}

func TestOperationPolicy_Replay(t *testing.T) {
	ctx := context.Background()
	repos, gateways := initTestReposAndGateways(t, ctx, &app.Config{}, baseSeeder)
	uc := interactor.NewContainer(repos, gateways)

	otherID := user.NewID()
	other, err := user.New().ID(otherID).Auth(user.AuthFromOIDCSub("reearth|" + otherID.String())).Name("other").Build()
	require.NoError(t, err)
	require.NoError(t, repos.User.Save(ctx, other))
	owners, err := repos.User.FindByIDs(ctx, id.UserIDList{uID})
	require.NoError(t, err)

	zip, err := os.ReadFile("../pkg/plugin/pluginpack/testdata/test.zip")
	require.NoError(t, err)
	vp, err := uc.Plugin.Create(ctx, owners[0], bytes.NewReader(zip), false)
	require.NoError(t, err)
	require.Equal(t, pluginID, vp.Plugin().ID().String())
	active := true
	_, err = uc.Plugin.Update(ctx, interfaces.UpdatePluginParam{Publisher: owners[0], PluginID: vp.Plugin().ID(), Active: &active})
	require.NoError(t, err)

	e := StartServerWithRepos(t, &app.Config{}, repos, gateways)

	t.Run("anonymous", func(t *testing.T) {
		for name, query := range signedInMutations {
			t.Run(name, func(t *testing.T) {
				res := postGraphQL(e, query, nil)
				assert.Contains(t, firstErrorMessage(res), interfaces.ErrOperationDenied.Error())
			})
		}
	})

	t.Run("other user", func(t *testing.T) {
		res := postGraphQL(e, signedInMutations["updatePlugin"], &otherID)
		assert.Contains(t, firstErrorMessage(res), "cannot update other's plugin")
		pl, err := repos.Plugin.FindByID(ctx, vp.Plugin().ID(), nil)
		require.NoError(t, err)
		assert.True(t, pl.Active(), "updatePlugin by another user must not change the plugin")

		res = postGraphQL(e, signedInMutations["updateVersion"], &otherID)
		assert.Contains(t, firstErrorMessage(res), "cannot update other's plugin")
		got, err := repos.Plugin.FindByVersion(ctx, vp.Plugin().ID(), "1.0.1")
		require.NoError(t, err)
		assert.Equal(t, vp.Version().Description(), got.Version().Description(), "updateVersion by another user must not change the version")
	})

	t.Run("owner", func(t *testing.T) {
		res := postGraphQL(e, signedInMutations["updateVersion"], &uID)
		res.NotContainsKey("errors")
		got, err := repos.Plugin.FindByVersion(ctx, vp.Plugin().ID(), "1.0.1")
		require.NoError(t, err)
		assert.Equal(t, "changed", got.Version().Description())

		res = postGraphQL(e, signedInMutations["updatePlugin"], &uID)
		res.NotContainsKey("errors")
		pl, err := repos.Plugin.FindByID(ctx, vp.Plugin().ID(), &uID)
		require.NoError(t, err)
		assert.False(t, pl.Active())
	})
}
