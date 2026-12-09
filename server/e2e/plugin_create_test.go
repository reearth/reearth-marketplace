package e2e

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"testing"

	"github.com/reearth/reearth-marketplace/server/internal/app"
	"github.com/reearth/reearth-marketplace/server/internal/usecase/gateway"
	"github.com/reearth/reearth-marketplace/server/internal/usecase/interactor"
	"github.com/reearth/reearth-marketplace/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-marketplace/server/internal/usecase/repo"
	"github.com/reearth/reearth-marketplace/server/pkg/id"
	"github.com/reearth/reearth-marketplace/server/pkg/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingFile struct {
	gateway.File
	store    map[string][]byte
	uploads  []string
	onUpload func(key string)
}

func (f *recordingFile) UploadPlugin(_ context.Context, vid id.VersionID, c []byte) error {
	f.store[vid.String()] = append([]byte(nil), c...)
	f.uploads = append(f.uploads, vid.String())
	if f.onUpload != nil {
		f.onUpload(vid.String())
	}
	return nil
}

type createFixture struct {
	ctx   context.Context
	repos *repo.Container
	uc    *interfaces.Container
	file  *recordingFile
	owner *user.User
	other *user.User
}

func newCreateFixture(t *testing.T) *createFixture {
	t.Helper()
	ctx := context.Background()
	repos, _ := initTestReposAndGateways(t, ctx, &app.Config{}, nil)
	rf := &recordingFile{store: map[string][]byte{}}
	uc := interactor.NewContainer(repos, &gateway.Container{File: rf})

	owner, err := user.New().NewID().Auth(user.AuthFromOIDCSub("test|owner")).Name("owner").Build()
	require.NoError(t, err)
	other, err := user.New().NewID().Auth(user.AuthFromOIDCSub("test|other")).Name("other").Build()
	require.NoError(t, err)
	require.NoError(t, repos.User.Save(ctx, owner))
	require.NoError(t, repos.User.Save(ctx, other))
	return &createFixture{ctx: ctx, repos: repos, uc: &uc, file: rf, owner: owner, other: other}
}

func (f *createFixture) create(u *user.User, zip []byte) error {
	_, err := f.uc.Plugin.Create(f.ctx, u, bytes.NewReader(zip), false)
	return err
}

func pluginZip(t *testing.T, version, js string) []byte {
	t.Helper()
	b, err := os.ReadFile("../pkg/plugin/pluginpack/testdata/test.zip")
	require.NoError(t, err)
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	require.NoError(t, err)
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range zr.File {
		w, err := zw.Create(f.Name)
		require.NoError(t, err)
		switch f.Name {
		case "test/index.js":
			_, err = w.Write([]byte(js))
			require.NoError(t, err)
			continue
		case "test/reearth.yml":
			_, err = w.Write([]byte(`{ "id": "testplugin", "version": "` + version + `", "name": "testplugin" }`))
			require.NoError(t, err)
			continue
		}
		r, err := f.Open()
		require.NoError(t, err)
		_, err = io.Copy(w, r)
		require.NoError(t, err)
		require.NoError(t, r.Close())
	}
	require.NoError(t, zw.Close())
	return out.Bytes()
}

func TestPluginCreate_RejectedCreateKeepsStoredZip(t *testing.T) {
	f := newCreateFixture(t)
	original := pluginZip(t, "1.0.1", "console.log('original')")
	require.NoError(t, f.create(f.owner, original))
	require.Equal(t, original, f.file.store["testplugin~1.0.1"])

	assert.Error(t, f.create(f.other, pluginZip(t, "1.0.1", "console.log('other')")))
	assert.True(t, bytes.Equal(original, f.file.store["testplugin~1.0.1"]), "a create by another user must not change the stored zip")
	assert.Len(t, f.file.uploads, 1, "a create by another user must not upload anything")

	assert.Error(t, f.create(f.owner, pluginZip(t, "1.0.1", "console.log('changed')")))
	assert.True(t, bytes.Equal(original, f.file.store["testplugin~1.0.1"]), "re-creating an existing version must not change the stored zip")
	assert.Len(t, f.file.uploads, 1, "re-creating an existing version must not upload anything")
}

func TestPluginCreate_NonOwnerNewVersionUploadsNothing(t *testing.T) {
	f := newCreateFixture(t)
	require.NoError(t, f.create(f.owner, pluginZip(t, "1.0.1", "console.log('owner')")))

	assert.EqualError(t, f.create(f.other, pluginZip(t, "1.0.2", "console.log('other')")), "plugin id already used")
	assert.Equal(t, []string{"testplugin~1.0.1"}, f.file.uploads, "a create under another user's plugin id must not upload anything")
}

func TestPluginCreate_HiddenPluginSameErrorForAnyVersion(t *testing.T) {
	f := newCreateFixture(t)
	vp, err := f.uc.Plugin.Create(f.ctx, f.owner, bytes.NewReader(pluginZip(t, "1.0.1", "console.log('owner')")), false)
	require.NoError(t, err)
	inactive := false
	_, err = f.uc.Plugin.Update(f.ctx, interfaces.UpdatePluginParam{Publisher: f.owner, PluginID: vp.Plugin().ID(), Active: &inactive})
	require.NoError(t, err)

	errExisting := f.create(f.other, pluginZip(t, "1.0.1", "console.log('other')"))
	errMissing := f.create(f.other, pluginZip(t, "9.9.9", "console.log('other')"))
	require.Error(t, errExisting)
	require.Error(t, errMissing)
	assert.Equal(t, errMissing.Error(), errExisting.Error(), "the error must not depend on which versions exist")
}

func TestPluginCreate_NonOwnerDuringOwnerUploadKeepsOwnerZip(t *testing.T) {
	f := newCreateFixture(t)
	require.NoError(t, f.create(f.owner, pluginZip(t, "1.0.0", "console.log('owner 1.0.0')")))

	ownerZip := pluginZip(t, "1.0.1", "console.log('owner 1.0.1')")
	var otherErr error
	f.file.onUpload = func(key string) {
		if key != "testplugin~1.0.1" {
			return
		}
		f.file.onUpload = nil
		otherErr = f.create(f.other, pluginZip(t, "1.0.1", "console.log('other')"))
	}
	require.NoError(t, f.create(f.owner, ownerZip))

	assert.Error(t, otherErr)
	assert.True(t, bytes.Equal(ownerZip, f.file.store["testplugin~1.0.1"]), "the stored zip must be the owner's")
}
