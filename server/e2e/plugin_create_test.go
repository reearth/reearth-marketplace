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
	"github.com/reearth/reearth-marketplace/server/pkg/id"
	"github.com/reearth/reearth-marketplace/server/pkg/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingFile struct {
	gateway.File
	store map[string][]byte
}

func (f *recordingFile) UploadPlugin(_ context.Context, vid id.VersionID, c []byte) error {
	f.store[vid.String()] = append([]byte(nil), c...)
	return nil
}

func zipWithIndex(t *testing.T, js string) []byte {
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
		if f.Name == "test/index.js" {
			_, err = w.Write([]byte(js))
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

	original := zipWithIndex(t, "console.log('original')")
	vp, err := uc.Plugin.Create(ctx, owner, bytes.NewReader(original), false)
	require.NoError(t, err)
	key := vp.Version().ID().String()
	require.Equal(t, original, rf.store[key])

	_, err = uc.Plugin.Create(ctx, other, bytes.NewReader(zipWithIndex(t, "console.log('other')")), false)
	assert.Error(t, err)
	assert.True(t, bytes.Equal(original, rf.store[key]), "a create by another user must not change the stored zip")

	_, err = uc.Plugin.Create(ctx, owner, bytes.NewReader(zipWithIndex(t, "console.log('changed')")), false)
	assert.Error(t, err)
	assert.True(t, bytes.Equal(original, rf.store[key]), "re-creating an existing version must not change the stored zip")
}
