package mongo

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/reearth/reearth-marketplace/server/internal/infrastructure/mongo/mongodoc"
	"github.com/reearth/reearth-marketplace/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-marketplace/server/pkg/id"
	"github.com/reearth/reearth-marketplace/server/pkg/plugin"
	"github.com/reearth/reearth-marketplace/server/pkg/user"
	"github.com/reearth/reearthx/mongox"
	"github.com/reearth/reearthx/mongox/mongotest"
	"github.com/reearth/reearthx/rerror"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"go.mongodb.org/mongo-driver/bson"
)

func init() {
	mongotest.Env = "REEARTH_MARKETPLACE_DB"
}

func TestPlugin_FindByID(t *testing.T) {
	ctx := context.Background()
	db := mongotest.Connect(t)(t)
	r := NewPlugin(mongox.NewClientWithDatabase(db))

	uid := id.NewUserID()
	pid := id.MustPluginID("xxxxxx1aaas")

	pl, err := r.FindByID(ctx, pid, nil)
	assert.Equal(t, rerror.ErrNotFound, err)
	assert.Nil(t, pl)

	_, _ = db.Collection("plugin").InsertOne(ctx, bson.M{
		"id":          pid.String(),
		"publisherId": uid.String(),
		"active":      true,
	})

	pl, err = r.FindByID(ctx, pid, nil)
	assert.NoError(t, err)
	assert.Equal(t, plugin.New(uid).ID(pid).Active(true).MustBuild(), pl)

	_, _ = db.Collection("plugin").UpdateOne(ctx, bson.M{
		"id": pid.String(),
	}, bson.M{
		"$set": bson.M{"active": false},
	})

	pl, err = r.FindByID(ctx, pid, nil)
	assert.Equal(t, rerror.ErrNotFound, err)
	assert.Nil(t, pl)

	pl, err = r.FindByID(ctx, pid, uid.Ref())
	assert.NoError(t, err)
	assert.Equal(t, plugin.New(uid).ID(pid).Active(false).MustBuild(), pl)
}

func TestPlugin_PublisherOf(t *testing.T) {
	ctx := context.Background()
	db := mongotest.Connect(t)(t)
	r := NewPlugin(mongox.NewClientWithDatabase(db))

	uid := id.NewUserID()
	pid := id.MustPluginID("xxxxxx1aaas")

	got, err := r.PublisherOf(ctx, pid)
	assert.Equal(t, rerror.ErrNotFound, err)
	assert.Nil(t, got)

	_, err = db.Collection("plugin").InsertOne(ctx, bson.M{
		"id":          pid.String(),
		"publisherId": uid.String(),
		"active":      false,
	})
	assert.NoError(t, err)

	got, err = r.PublisherOf(ctx, pid)
	assert.NoError(t, err)
	assert.Equal(t, &uid, got)
}

func TestPlugin_FindByIDs(t *testing.T) {
	ctx := context.Background()
	db := mongotest.Connect(t)(t)
	r := NewPlugin(mongox.NewClientWithDatabase(db))

	uid := id.NewUserID()
	pid := id.MustPluginID("xxxxxx1aaas")
	pid2 := id.MustPluginID("xxxxxx1aaas2")

	pl, err := r.FindByIDs(ctx, []plugin.ID{pid}, nil)
	assert.Nil(t, err)
	assert.Nil(t, pl)

	_, _ = db.Collection("plugin").InsertOne(ctx, bson.M{
		"id":          pid.String(),
		"publisherId": uid.String(),
		"active":      true,
	})

	pl, err = r.FindByIDs(ctx, []plugin.ID{pid, pid2}, nil)
	assert.NoError(t, err)
	assert.Equal(t, []*plugin.Plugin{plugin.New(uid).ID(pid).Active(true).MustBuild()}, pl)

	_, _ = db.Collection("plugin").UpdateOne(ctx, bson.M{
		"id": pid.String(),
	}, bson.M{
		"$set": bson.M{"active": false},
	})

	pl, err = r.FindByIDs(ctx, []plugin.ID{pid}, nil)
	assert.Nil(t, err)
	assert.Nil(t, pl)

	pl, err = r.FindByIDs(ctx, []plugin.ID{pid}, uid.Ref())
	assert.NoError(t, err)
	assert.Equal(t, []*plugin.Plugin{plugin.New(uid).ID(pid).Active(false).MustBuild()}, pl)
}

func TestPlugin_Create(t *testing.T) {
	connect := mongotest.Connect(t)

	now1 := time.Now().UTC().Truncate(time.Millisecond)
	now2 := time.Now().Add(time.Second).UTC().Truncate(time.Millisecond)

	publisherID := user.NewID()

	version1, err := plugin.NewPartialVersion().
		Version("0.0.1").
		Name("Test Plugin").
		Author("tester").
		Description("plugin description").
		Readme("# test-plugin\n").
		CreatedAt(now1).
		UpdatedAt(now1).
		PublishedAt(now1).
		Build()
	assert.NoError(t, err)

	plugin1 := plugin.New(publisherID).
		NewID("test-plugin").
		Type("REEARTH").
		Active(false).
		Downloads(0).
		Like(0).
		Core(true).
		CreatedAt(now1).
		UpdatedAt(now1).
		LatestVersion(version1).
		MustBuild()

	versioned1, err := plugin.Versioned(plugin1).
		Downloads(0).
		Active(true).
		Build()
	assert.NoError(t, err)

	versioned2, err := plugin.Versioned(plugin1).
		Version("0.0.2").
		CreatedAt(now2).
		Description("plugin description 0.0.2").
		Readme("# test plugin 0.0.2\n").
		Downloads(0).
		Active(true).
		Build()
	assert.NoError(t, err)

	t.Run("New", func(t *testing.T) {
		db := connect(t)
		r := NewPlugin(mongox.NewClientWithDatabase(db)).(*pluginRepo)

		ctx := context.Background()

		if err := r.Create(ctx, versioned1); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
		wantPluginDoc, wantVersionDoc := mongodoc.NewVersionedPlugin(versioned1)

		var pc mongox.SliceConsumer[mongodoc.PluginDocument]
		if err := r.pluginClient().FindOne(ctx, bson.M{"id": versioned1.Plugin().ID().String()}, &pc); err != nil {
			t.Errorf("find new plugin: %v", err)
		}
		assert.Equal(t, wantPluginDoc, &pc.Result[0])
		var pvc mongox.SliceConsumer[mongodoc.PluginVersionDocument]
		if err := r.pluginVersionClient().FindOne(ctx, bson.M{"id": versioned1.Version().ID().String()}, &pvc); err != nil {
			t.Errorf("find new plugin version: %v", err)
		}
		assert.Equal(t, wantVersionDoc, &pvc.Result[0])
	})
	t.Run("NewVersion", func(t *testing.T) {
		db := connect(t)
		r := NewPlugin(mongox.NewClientWithDatabase(db)).(*pluginRepo)

		ctx := context.Background()
		if err := r.Create(ctx, versioned1); err != nil {
			t.Errorf("create version 0.0.1: %v", err)
		}
		if err := r.Create(ctx, versioned2); err != nil {
			t.Errorf("create version 0.0.2: %v", err)
		}
		if _, err := r.UpdateLatest(ctx, versioned2.Plugin()); err != nil {
			t.Errorf("update latest: %v", err)
		}
		wantPluginDoc, wantVersionDoc := mongodoc.NewVersionedPlugin(versioned2)
		var pc mongox.SliceConsumer[mongodoc.PluginDocument]
		if err := r.pluginClient().FindOne(ctx, bson.M{"id": versioned2.Plugin().ID().String()}, &pc); err != nil {
			t.Errorf("find plugin: %v", err)
		}
		assert.Equal(t, wantPluginDoc, &pc.Result[0])
		var pvc mongox.SliceConsumer[mongodoc.PluginVersionDocument]
		if err := r.pluginVersionClient().FindOne(ctx, bson.M{"id": versioned2.Version().ID().String()}, &pvc); err != nil {
			t.Errorf("find new plugin version: %v", err)
		}
		assert.Equal(t, wantVersionDoc, &pvc.Result[0])
	})
	t.Run("KeepStatus", func(t *testing.T) {
		db := connect(t)
		r := NewPlugin(mongox.NewClientWithDatabase(db)).(*pluginRepo)
		ctx := context.Background()
		if err := r.Create(ctx, versioned1); err != nil {
			t.Errorf("create version 0.0.1: %v", err)
		}
		if err := r.pluginClient().UpdateMany(ctx,
			bson.M{"id": versioned2.Plugin().ID().String()},
			bson.M{"active": true, "downloads": 1000, "like": 10000},
		); err != nil {
			t.Errorf("update: %v", err)
		}
		if err := r.Create(ctx, versioned2); err != nil {
			t.Errorf("create version 0.0.2: %v", err)
		}
		var pc mongox.SliceConsumer[mongodoc.PluginDocument]
		if err := r.pluginClient().FindOne(ctx, bson.M{"id": versioned2.Plugin().ID().String()}, &pc); err != nil {
			t.Errorf("find plugin: %v", err)
		}
		pd := pc.Result[0]
		assert.Equal(t, true, pd.Active)
		assert.Equal(t, int64(1000), pd.Downloads)
		assert.Equal(t, int64(10000), pd.Like)
	})
	t.Run("ConflictVersion", func(t *testing.T) {
		db := connect(t)
		r := NewPlugin(mongox.NewClientWithDatabase(db)).(*pluginRepo)

		ctx := context.Background()
		if err := r.Create(ctx, versioned1); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
		err := r.Create(ctx, versioned1)
		assert.ErrorContains(t, err, "version already exists")
	})
	t.Run("AlreadyUsed", func(t *testing.T) {
		db := connect(t)
		r := NewPlugin(mongox.NewClientWithDatabase(db)).(*pluginRepo)

		ctx := context.Background()
		if err := r.Create(ctx, versioned1); err != nil {
			t.Errorf("create version 0.0.1: %v", err)
		}

		otherID := user.NewID()
		plugin2 := plugin.New(otherID).
			ID(plugin1.ID()).
			LatestVersion(version1).
			MustBuild()

		versioned, err := plugin.Versioned(plugin2).Build()
		assert.NoError(t, err)
		err = r.Create(ctx, versioned)
		assert.ErrorContains(t, err, "plugin id already used")
	})
}

func Test_pluginRepo_Search(t *testing.T) {
	now1 := time.Now().UTC().Truncate(time.Millisecond)
	now2 := time.Now().Add(time.Second).UTC().Truncate(time.Millisecond)

	publisherID := user.NewID()

	version1, err := plugin.NewPartialVersion().
		Version("0.0.1").
		Name("Test Plugin").
		Author("tester").
		Description("plugin description").
		Readme("# test-plugin\n").
		CreatedAt(now1).
		UpdatedAt(now1).
		PublishedAt(now1).
		Build()
	assert.NoError(t, err)

	plugin1 := plugin.New(publisherID).
		NewID("test-plugin").
		Type("REEARTH").
		Active(true).
		Downloads(0).
		Like(0).
		Core(false).
		CreatedAt(now1).
		UpdatedAt(now1).
		LatestVersion(version1).
		MustBuild()

	version2, err := plugin.NewPartialVersion().
		Version("0.0.2").
		Name("Test Plugin 2").
		Author("tester").
		Description("plugin description 2").
		Readme("# test-plugin 2\n").
		CreatedAt(now2).
		UpdatedAt(now2).
		PublishedAt(now2).
		Build()
	assert.NoError(t, err)

	plugin2 := plugin.New(publisherID).
		NewID("test-plugin-2").
		Type("REEARTH").
		Active(true).
		Downloads(0).
		Like(0).
		Core(false).
		CreatedAt(now2).
		UpdatedAt(now2).
		LatestVersion(version2).
		MustBuild()

	versioned1, err := plugin.Versioned(plugin1).
		Downloads(0).
		Active(true).
		Build()
	assert.NoError(t, err)

	versioned2, err := plugin.Versioned(plugin2).
		Downloads(0).
		Active(true).
		Build()
	assert.NoError(t, err)

	connect := mongotest.Connect(t)
	t.Run("Pagination", func(t *testing.T) {
		ctx := context.Background()
		db := connect(t)
		r := NewPlugin(mongox.NewClientWithDatabase(db))
		if err := r.Create(ctx, versioned1); err != nil {
			t.Fatalf("failed to create versioned1: %v", err)
		}
		if err := r.Create(ctx, versioned2); err != nil {
			t.Fatalf("failed to create versioned2: %v", err)
		}
		first := 1
		sort := "PUBLISHEDAT_DESC"
		ps1, pi1, err := r.Search(ctx, nil, &interfaces.SearchPluginParam{
			First: &first,
			Sort:  sort,
		})
		if err != nil {
			t.Errorf("search: unexpected error: %v", err)
		}
		assert.Equal(t, int64(2), pi1.TotalCount)
		assert.Equal(t, 1, len(ps1))
		assert.Equal(t, versioned2, ps1[0])
		assert.Equal(t, true, pi1.HasNextPage)

		ps2, pi2, err := r.Search(ctx, nil, &interfaces.SearchPluginParam{
			First: &first,
			After: pi1.EndCursor.StringRef(),
			Sort:  sort,
		})
		if err != nil {
			t.Errorf("search with after: unexpected error: %v", err)
		}
		assert.Equal(t, 1, len(ps2))
		assert.Equal(t, versioned1, ps2[0])
		assert.Equal(t, false, pi2.HasNextPage)
	})

	t.Run("PaginationOffset", func(t *testing.T) {
		ctx := context.Background()
		db := connect(t)
		r := NewPlugin(mongox.NewClientWithDatabase(db))
		if err := r.Create(ctx, versioned1); err != nil {
			t.Fatalf("failed to create versioned1: %v", err)
		}
		if err := r.Create(ctx, versioned2); err != nil {
			t.Fatalf("failed to create versioned2: %v", err)
		}
		first := 1
		offset := 1
		sort := "PUBLISHEDAT_DESC"
		ps1, pi1, err := r.Search(ctx, nil, &interfaces.SearchPluginParam{
			First:  &first,
			Offset: &offset,
			Sort:   sort,
		})
		if err != nil {
			t.Errorf("search: unexpected error: %v", err)
		}
		assert.Equal(t, int64(2), pi1.TotalCount)
		assert.Equal(t, 1, len(ps1))
		assert.Equal(t, versioned1, ps1[0])
		assert.Equal(t, false, pi1.HasNextPage)
	})
}

func TestCorePlugin_FindByID(t *testing.T) {
	ctx := context.Background()
	db := mongotest.Connect(t)(t)
	r := NewPlugin(mongox.NewClientWithDatabase(db))

	uid := id.NewUserID()
	pid := id.MustPluginID("xxxxxx2aaas")

	_, _ = db.Collection("plugin").InsertOne(ctx, bson.M{
		"id":          pid.String(),
		"publisherId": uid.String(),
		"active":      true,
		"core":        true,
	})

	pl, err := r.FindByID(ctx, pid, nil)
	assert.NoError(t, err)
	assert.Equal(t, plugin.New(uid).ID(pid).Active(true).Core(true).MustBuild(), pl)

}

func TestPluginRepo_IncrementDownloads(t *testing.T) {
	ctx := context.Background()
	db := mongotest.Connect(t)(t)
	r := NewPlugin(mongox.NewClientWithDatabase(db)).(*pluginRepo)

	uid := user.NewID()
	version, err := plugin.NewPartialVersion().Version("0.0.1").Build()
	assert.NoError(t, err)
	pl := plugin.New(uid).NewID("test-plugin").Active(true).Downloads(5).LatestVersion(version).MustBuild()
	vp, err := plugin.Versioned(pl).Build()
	assert.NoError(t, err)
	assert.NoError(t, r.Create(ctx, vp))

	assert.NoError(t, r.IncrementDownloads(ctx, vp.Plugin().ID(), vp.Version().ID()))

	gotPlugin, err := r.FindByID(ctx, vp.Plugin().ID(), nil)
	assert.NoError(t, err)
	assert.Equal(t, int64(6), gotPlugin.Downloads())

	gotVersioned, err := r.FindByVersion(ctx, vp.Plugin().ID(), "0.0.1")
	assert.NoError(t, err)
	assert.Equal(t, int64(1), gotVersioned.Version().Downloads())
}

func TestPluginRepo_IncrementDownloads_NotFound(t *testing.T) {
	ctx := context.Background()
	db := mongotest.Connect(t)(t)
	r := NewPlugin(mongox.NewClientWithDatabase(db)).(*pluginRepo)

	uid := user.NewID()
	version, err := plugin.NewPartialVersion().Version("0.0.1").Build()
	assert.NoError(t, err)
	pl := plugin.New(uid).NewID("test-plugin").Active(true).Downloads(5).LatestVersion(version).MustBuild()
	vp, err := plugin.Versioned(pl).Build()
	assert.NoError(t, err)
	assert.NoError(t, r.Create(ctx, vp))

	// a missing version returns not found and leaves the plugin counter untouched
	missingVID, err := id.NewVersionID(vp.Plugin().ID(), "9.9.9")
	assert.NoError(t, err)
	assert.ErrorIs(t, r.IncrementDownloads(ctx, vp.Plugin().ID(), missingVID), rerror.ErrNotFound)
	got, err := r.FindByID(ctx, vp.Plugin().ID(), nil)
	assert.NoError(t, err)
	assert.Equal(t, int64(5), got.Downloads())

	// a missing plugin returns not found
	assert.ErrorIs(t, r.IncrementDownloads(ctx, id.MustPluginID("missing-plugin"), vp.Version().ID()), rerror.ErrNotFound)
}

// TestPluginRepo_Search_LikedFilterCapsLikeLookup is a regression test for SCA-07: the liked
// filter loaded every like document for a user into memory with no limit or projection, so
// memory use and the $in clause it built scaled with a user's entire lifetime like count. This
// lowers maxLikedIDsForFilter for the duration of the test to confirm the cap is actually
// applied by the query rather than just declared.
func TestPluginRepo_Search_LikedFilterCapsLikeLookup(t *testing.T) {
	original := maxLikedIDsForFilter
	maxLikedIDsForFilter = 3
	defer func() { maxLikedIDsForFilter = original }()

	ctx := context.Background()
	db := mongotest.Connect(t)(t)
	r := NewPlugin(mongox.NewClientWithDatabase(db)).(*pluginRepo)

	uid := id.NewUserID()
	const likedCount = 5
	pluginIDs := make([]any, likedCount)
	likeDocs := make([]any, likedCount)
	for i := 0; i < likedCount; i++ {
		pid := fmt.Sprintf("liked-plugin-%d", i)
		pluginIDs[i] = bson.M{
			"id":          pid,
			"publisherId": uid.String(),
			"active":      true,
			"createdAt":   time.Now().Add(time.Duration(i) * time.Second),
		}
		likeDocs[i] = bson.M{
			"userId":   uid.String(),
			"pluginId": pid,
		}
	}
	_, err := r.pluginClient().Client().InsertMany(ctx, pluginIDs)
	assert.NoError(t, err)
	_, err = r.pluginLikeClient().Client().InsertMany(ctx, likeDocs)
	assert.NoError(t, err)

	liked := true
	first := 100
	ps, pageInfo, err := r.Search(ctx, uid.Ref(), &interfaces.SearchPluginParam{
		Liked: &liked,
		First: &first,
		Sort:  "CREATEDAT_DESC",
	})
	assert.NoError(t, err)
	assert.LessOrEqual(t, pageInfo.TotalCount, int64(maxLikedIDsForFilter),
		"the liked filter must not consider more likes than the cap allows")

	// The likes were inserted in order, so the newest three are liked-plugin-2..4.
	gotIDs := lo.Map(ps, func(p *plugin.VersionedPlugin, _ int) string { return p.Plugin().ID().String() })
	assert.Equal(t, []string{"liked-plugin-4", "liked-plugin-3", "liked-plugin-2"}, gotIDs,
		"truncation must keep the newest likes, not an arbitrary subset")
}

// TestPluginRepo_Init_CreatesSearchIndexes is a regression test for SCA-05: active, type,
// tags, name, and createdAt had no supporting index, so the base "active: true" filter and
// the default createdAt sort forced a collection scan on every search regardless of keyword.
func TestPluginRepo_Init_CreatesSearchIndexes(t *testing.T) {
	ctx := context.Background()
	db := mongotest.Connect(t)(t)
	r := NewPlugin(mongox.NewClientWithDatabase(db)).(*pluginRepo)

	cur, err := r.pluginClient().Client().Indexes().List(ctx)
	assert.NoError(t, err)
	var indexes []bson.M
	assert.NoError(t, cur.All(ctx, &indexes))

	indexedFields := map[string]bool{}
	for _, idx := range indexes {
		key, ok := idx["key"].(bson.M)
		if !ok {
			continue
		}
		for field := range key {
			indexedFields[field] = true
		}
	}

	for _, field := range []string{"active", "type", "tags", "name", "createdAt"} {
		assert.True(t, indexedFields[field], "expected an index on %q", field)
	}
}

func TestClampPageSize(t *testing.T) {
	first := 5
	oversized := 100000
	zero := 0
	negative := -1

	got, err := clampPageSize(nil)
	assert.NoError(t, err)
	assert.Equal(t, defaultPageSize, got)

	got, err = clampPageSize(&zero)
	assert.NoError(t, err)
	assert.Equal(t, 0, got)

	_, err = clampPageSize(&negative)
	assert.ErrorIs(t, err, interfaces.ErrInvalidPageSize)

	got, err = clampPageSize(&first)
	assert.NoError(t, err)
	assert.Equal(t, 5, got)

	got, err = clampPageSize(&oversized)
	assert.NoError(t, err)
	assert.Equal(t, maxPageSize, got)
}

func seedActivePlugins(t *testing.T, ctx context.Context, db *mongox.ClientCollection, uid id.UserID, count int) {
	t.Helper()
	docs := make([]any, count)
	for i := 0; i < count; i++ {
		docs[i] = bson.M{
			"id":          fmt.Sprintf("test-plugin-%d", i),
			"publisherId": uid.String(),
			"active":      true,
			"createdAt":   time.Now().Add(time.Duration(i) * time.Second),
		}
	}
	_, err := db.Client().InsertMany(ctx, docs)
	assert.NoError(t, err)
}

// TestPluginRepo_Search_CapsPageSize is a regression test for SCA-02: first/last flowed
// straight into SetLimit with no maximum, and requesting neither at all left the query with
// no limit clause whatsoever, returning the entire matching collection.
func TestPluginRepo_Search_CapsPageSize(t *testing.T) {
	ctx := context.Background()
	db := mongotest.Connect(t)(t)
	r := NewPlugin(mongox.NewClientWithDatabase(db)).(*pluginRepo)

	uid := id.NewUserID()
	seedActivePlugins(t, ctx, r.pluginClient(), uid, maxPageSize+20)

	t.Run("oversized first is capped", func(t *testing.T) {
		oversized := 100000
		ps, _, err := r.Search(ctx, nil, &interfaces.SearchPluginParam{First: &oversized, Sort: "CREATEDAT_DESC"})
		assert.NoError(t, err)
		assert.LessOrEqual(t, len(ps), maxPageSize)
	})

	t.Run("no first or last still returns a bounded page, not the whole collection", func(t *testing.T) {
		ps, pageInfo, err := r.Search(ctx, nil, &interfaces.SearchPluginParam{Sort: "CREATEDAT_DESC"})
		assert.NoError(t, err)
		assert.Equal(t, defaultPageSize, len(ps))
		assert.True(t, pageInfo.HasNextPage, "a truncated default page must report that more results exist")
	})

	t.Run("first 0 returns an empty page", func(t *testing.T) {
		zero := 0
		ps, _, err := r.Search(ctx, nil, &interfaces.SearchPluginParam{First: &zero, Sort: "CREATEDAT_DESC"})
		assert.NoError(t, err)
		assert.Empty(t, ps)
	})

	t.Run("negative first or last is rejected", func(t *testing.T) {
		negative := -5
		_, _, err := r.Search(ctx, nil, &interfaces.SearchPluginParam{First: &negative, Sort: "CREATEDAT_DESC"})
		assert.ErrorIs(t, err, interfaces.ErrInvalidPageSize)
		_, _, err = r.Search(ctx, nil, &interfaces.SearchPluginParam{Last: &negative, Sort: "CREATEDAT_DESC"})
		assert.ErrorIs(t, err, interfaces.ErrInvalidPageSize)
	})
}
