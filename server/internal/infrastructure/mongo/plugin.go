package mongo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/reearth/reearth-marketplace/server/internal/infrastructure/mongo/mongodoc"
	"github.com/reearth/reearth-marketplace/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-marketplace/server/internal/usecase/repo"
	"github.com/reearth/reearth-marketplace/server/pkg/id"
	"github.com/reearth/reearth-marketplace/server/pkg/plugin"
	"github.com/reearth/reearthx/log"
	"github.com/reearth/reearthx/mongox"
	"github.com/reearth/reearthx/rerror"
	"github.com/reearth/reearthx/usecasex"
	"github.com/samber/lo"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

type pluginRepo struct {
	client *mongox.Client
}

func (r *pluginRepo) Liked(ctx context.Context, user id.UserID, id plugin.ID) (bool, error) {
	var c mongox.SliceConsumer[mongodoc.PluginLikeDocument]
	err := r.pluginLikeClient().FindOne(
		ctx,
		bson.M{"userId": user.String(), "pluginId": id.String()},
		&c,
	)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, rerror.ErrNotFound) {
		return false, nil
	}
	return false, err
}

func (r *pluginRepo) FindByVersion(ctx context.Context, id plugin.ID, version string) (*plugin.VersionedPlugin, error) {
	var pc mongodoc.PluginConsumer
	if err := r.pluginClient().FindOne(ctx, bson.M{
		"id": id.String(),
	}, &pc); err != nil {
		return nil, err
	}

	var pvc mongox.SliceConsumer[mongodoc.PluginVersionDocument]
	if err := r.pluginVersionClient().FindOne(ctx, bson.M{
		"pluginId": id.String(),
		"version":  version,
	}, &pvc); err != nil {
		return nil, err
	}

	pvd := pvc.Result[0]
	return plugin.Versioned(pc.Rows[0]).
		Version(pvd.Version).
		Name(pvd.Name).
		Author(pvd.Author).
		Active(pvd.Active).
		Downloads(pvd.Downloads).
		Description(pvd.Description).
		Repository(pvd.Repository).
		Readme(pvd.Readme).
		Icon(pvd.Icon).
		CreatedAt(pvd.CreatedAt).
		UpdatedAt(pvd.UpdatedAt).
		PublishedAt(pvd.PublishedAt).
		Checksum(pvd.Checksum).
		Build()
}

func (r *pluginRepo) PublisherOf(ctx context.Context, pid plugin.ID) (*id.UserID, error) {
	var doc mongodoc.PluginDocument
	err := r.pluginClient().Client().FindOne(ctx,
		bson.M{"id": pid.String()},
		options.FindOne().SetProjection(bson.M{"publisherId": 1}),
	).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, rerror.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find plugin publisher: %w", err)
	}
	uid, err := id.UserIDFrom(doc.PublisherID)
	if err != nil {
		return nil, fmt.Errorf("parse plugin publisher: %w", err)
	}
	return &uid, nil
}

func (r *pluginRepo) SaveVersion(ctx context.Context, v *plugin.Version) error {
	if err := r.pluginVersionClient().SaveOne(ctx, v.ID().String(), mongodoc.NewVersion(v)); err != nil {
		return err
	}
	return nil
}

// IncrementDownloads bumps the version and plugin download counters with two
// single-document $inc updates. They are deliberately not wrapped in a
// transaction, since concurrent $inc on the same document inside transactions
// raises WriteConflict. If the second update fails, the two totals can differ
// by one. The version is updated first so a missing version fails before the
// plugin counter changes.
func (r *pluginRepo) IncrementDownloads(ctx context.Context, pid plugin.ID, vid plugin.VersionID) error {
	res, err := r.pluginVersionClient().Client().UpdateOne(ctx,
		bson.M{"id": vid.String()},
		bson.M{"$inc": bson.M{"downloads": 1}},
	)
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return rerror.ErrNotFound
	}
	res, err = r.pluginClient().Client().UpdateOne(ctx,
		bson.M{"id": pid.String()},
		bson.M{"$inc": bson.M{"downloads": 1}},
	)
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return rerror.ErrNotFound
	}
	return nil
}

func NewPlugin(client *mongox.Client) repo.Plugin {
	r := &pluginRepo{client: client}
	r.init()
	return r
}

func (r *pluginRepo) init() {
	initIndexes(
		context.Background(),
		r.pluginClient(),
		[]string{"publisherId", "publishedAt", "downloads", "active", "type", "tags", "name", "createdAt"},
		[]string{"id"},
	)
	initIndexes(
		context.Background(),
		r.pluginLikeClient(),
		nil,
		[]string{"userId,pluginId"},
	)
}

func (r *pluginRepo) pluginClient() *mongox.ClientCollection {
	return r.client.WithCollection("plugin")
}

func (r *pluginRepo) pluginVersionClient() *mongox.ClientCollection {
	return r.client.WithCollection("plugin_version")
}

func (r *pluginRepo) pluginLikeClient() *mongox.ClientCollection {
	return r.client.WithCollection("plugin_like")
}

func (r *pluginRepo) Create(ctx context.Context, p *plugin.VersionedPlugin) error {
	pluginDoc, pluginVersionDoc := mongodoc.NewVersionedPlugin(p)
	res := r.pluginClient().Client().FindOneAndUpdate(ctx,
		bson.M{"id": pluginDoc.ID, "type": pluginDoc.Type},
		bson.M{
			"$setOnInsert": bson.M{
				"id":          pluginDoc.ID,
				"type":        pluginDoc.Type,
				"active":      pluginDoc.Active,
				"core":        pluginDoc.Core,
				"createdAt":   pluginDoc.CreatedAt,
				"tags":        pluginDoc.Tags,
				"image":       pluginDoc.Images,
				"publisherId": pluginDoc.PublisherID,
				"publishedAt": pluginDoc.PublishedAt,
				"downloads":   pluginDoc.Downloads,
				"like":        pluginDoc.Like,
			},
			"$set": bson.M{
				"name":          pluginDoc.Name,
				"author":        pluginDoc.Author,
				"description":   pluginDoc.Description,
				"icon":          pluginDoc.Icon,
				"repository":    pluginDoc.Repository,
				"readme":        pluginDoc.Readme,
				"latestVersion": pluginDoc.LatestVersion,
				"updatedAt":     pluginDoc.UpdatedAt,
			},
		},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	)
	if err := res.Err(); err != nil {
		if mongo.IsDuplicateKeyError(err) {
			return fmt.Errorf("plugin id already used")
		}
		return fmt.Errorf("find or insert plugin: %w", err)
	}
	var pd mongodoc.PluginDocument
	if err := res.Decode(&pd); err != nil {
		return fmt.Errorf("decode plugin(id=%s): %w", pluginDoc.ID, err)
	}
	if p.Plugin().PublisherID().String() != pd.PublisherID {
		return fmt.Errorf("plugin id already used")
	}
	var pvc mongox.SliceConsumer[mongodoc.PluginVersionDocument]
	if err := r.pluginVersionClient().FindOne(ctx, bson.M{
		"id":      pluginVersionDoc.ID,
		"version": pluginVersionDoc.Version,
	}, &pvc); err != nil && !errors.Is(err, rerror.ErrNotFound) {
		return fmt.Errorf("find plugin version: %w", err)
	}
	if len(pvc.Result) > 0 {
		return fmt.Errorf("plugin version already exists")
	}
	if err := r.pluginVersionClient().SaveOne(ctx, pluginVersionDoc.ID, pluginVersionDoc); err != nil {
		return fmt.Errorf("save plugin version: %w", err)
	}
	return nil
}

func (r *pluginRepo) FindByID(ctx context.Context, id plugin.ID, user *id.UserID) (*plugin.Plugin, error) {
	var consumer mongodoc.PluginConsumer
	f := bson.M{
		"id":     id.String(),
		"active": true,
	}
	if user != nil {
		f = bson.M{
			"$or": bson.A{
				f,
				bson.M{
					"id":          id.String(),
					"publisherId": user.String(),
				},
			},
		}
	}
	if err := r.pluginClient().FindOne(ctx, f, &consumer); err != nil {
		return nil, err
	}
	return consumer.Rows[0], nil
}

func (r *pluginRepo) FindByIDs(ctx context.Context, ids []plugin.ID, user *id.UserID) ([]*plugin.Plugin, error) {
	var consumer mongodoc.PluginConsumer
	idStrings := lo.Map(ids, func(id plugin.ID, _ int) string {
		return id.String()
	})
	f := bson.M{
		"id": bson.M{
			"$in": idStrings,
		},
		"active": true,
	}
	if user != nil {
		f = bson.M{
			"$or": bson.A{
				f,
				bson.M{
					"id": bson.M{
						"$in": idStrings,
					},
					"publisherId": user.String(),
				},
			},
		}
	}
	if err := r.pluginClient().Find(ctx, f, &consumer); err != nil {
		return nil, err
	}
	return consumer.Rows, nil
}

func (r *pluginRepo) Save(ctx context.Context, p *plugin.Plugin) error {
	pluginDoc := mongodoc.NewPlugin(p)
	return r.pluginClient().SaveOne(ctx, pluginDoc.ID, pluginDoc)
}

// maxLikedIDsForFilter bounds the like-lookup that backs the liked-plugin search
// filter, so its memory use and the $in clause it builds stay bounded even for
// an account with an unusually large number of likes, instead of scaling with
// that account's entire lifetime like count. Past the cap only the newest likes
// are kept, so the filter silently drops the oldest ones. Likes are unique per
// user and plugin, so the cap can only be reached once the catalog itself has
// more plugins than this.
var maxLikedIDsForFilter int64 = 10000

func (r *pluginRepo) Search(ctx context.Context, user *id.UserID, param *interfaces.SearchPluginParam) ([]*plugin.VersionedPlugin, *usecasex.PageInfo, error) {
	var conditions []bson.M
	conditions = append(conditions, bson.M{
		"active": true,
	})
	if param.Keyword != nil {
		keywordMatcher := bson.M{"$regex": regexp.QuoteMeta(*param.Keyword), "$options": "i"}
		conditions = append(conditions, bson.M{
			"$or": bson.A{
				bson.M{"id": keywordMatcher},
				bson.M{"name": keywordMatcher},
				bson.M{"description": keywordMatcher},
				bson.M{"author": keywordMatcher},
				bson.M{"tags": keywordMatcher},
			},
		})
	}
	if len(param.Tags) > 0 {
		conditions = append(conditions, bson.M{
			"tags": bson.M{"$all": param.Tags},
		})
	}
	if param.Publisher != nil {
		conditions = append(conditions, bson.M{
			"publisherId": *param.Publisher,
		})
	}
	if len(param.Types) > 0 {
		conditions = append(conditions, bson.M{
			"type": bson.M{"$in": param.Types},
		})
	}
	if param.Liked != nil && user != nil {
		var c mongox.SliceConsumer[mongodoc.PluginLikeDocument]
		likeFindOption := options.Find().
			SetProjection(bson.M{"pluginId": 1, "_id": 0}).
			SetSort(bson.D{{Key: "_id", Value: -1}}).
			SetLimit(maxLikedIDsForFilter)
		if err := r.pluginLikeClient().Find(ctx, bson.M{"userId": user.String()}, &c, likeFindOption); err != nil {
			if !errors.Is(err, rerror.ErrNotFound) && !errors.Is(err, io.EOF) {
				return nil, nil, err
			}
		}
		if int64(len(c.Result)) >= maxLikedIDsForFilter {
			log.Warnfc(ctx, "mongo: liked filter for user %s hit the cap of %d likes; older likes are excluded", user.String(), maxLikedIDsForFilter)
		}
		likedPluginIDs := lo.Map(c.Result, func(x mongodoc.PluginLikeDocument, _ int) string { return x.PluginID })
		conditions = append(conditions, bson.M{
			"id": bson.M{"$in": likedPluginIDs},
		})
	}

	totalCount, err := r.pluginClient().Count(ctx, toFilter(conditions))
	if err != nil {
		return nil, nil, err
	}

	sort, err := NewSort(param.Sort)
	if err != nil {
		return nil, nil, err
	}
	findOption := options.Find().SetSort(sort.SortOption())
	backward := param.Last != nil && param.First == nil
	requested := param.First
	if backward {
		requested = param.Last
	}
	limit, err := clampPageSize(requested)
	if err != nil {
		return nil, nil, err
	}
	findOption.SetLimit(int64(limit) + 1)
	if backward {
		if param.Before != nil {
			if sc, err := decodeSearchCursor(sort.Key, *param.Before); err == nil {
				conditions = append(conditions, sort.BeforeCondition(sc))
			}
		}
	} else {
		if param.After != nil {
			if sc, err := decodeSearchCursor(sort.Key, *param.After); err == nil {
				conditions = append(conditions, sort.AfterCondition(sc))
			}
		}
	}
	if param.Offset != nil {
		findOption.SetSkip(int64(*param.Offset))
	}
	cur, err := r.pluginClient().Client().Find(ctx, toFilter(conditions), findOption)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		_ = cur.Close(ctx)
	}()

	var ps []*plugin.VersionedPlugin
	for cur.Next(ctx) {
		var doc mongodoc.PluginDocument
		if err := cur.Decode(&doc); err != nil {
			return nil, nil, err
		}
		p, err := doc.Model()
		if err != nil {
			return nil, nil, err
		}
		vp, err := plugin.Versioned(p).Build()
		if err != nil {
			return nil, nil, err
		}
		ps = append(ps, vp)
	}
	if err := cur.Err(); err != nil {
		return nil, nil, err
	}

	hasNextPage := false
	hasPreviousPage := false
	if len(ps) > limit {
		if !backward {
			hasNextPage = true
		}
		if param.Last != nil {
			hasPreviousPage = true
		}
		ps = ps[:limit]
	}
	if param.Last != nil {
		slices.Reverse(ps)
	}
	if len(ps) == 0 {
		return nil, usecasex.EmptyPageInfo(), nil
	}
	startCursor, err := encodeSearchCursor(sort.Key, ps[0])
	if err != nil {
		return nil, nil, err
	}
	endCursor, err := encodeSearchCursor(sort.Key, ps[len(ps)-1])
	if err != nil {
		return nil, nil, err
	}
	return ps, usecasex.NewPageInfo(totalCount, startCursor, endCursor, hasNextPage, hasPreviousPage), nil
}

func (r *pluginRepo) Like(ctx context.Context, user id.UserID, id plugin.ID) error {
	newPluginLikeDoc := mongodoc.NewPluginLike(user, id)
	err := r.pluginLikeClient().Client().FindOneAndUpdate(ctx,
		bson.M{"pluginId": id.String(), "userId": user.String()},
		bson.M{"$setOnInsert": newPluginLikeDoc},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.Before),
	).Err()
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil
	}
	return fmt.Errorf("duplicated like")
}

func (r *pluginRepo) Unlike(ctx context.Context, user id.UserID, id plugin.ID) error {
	return r.pluginLikeClient().RemoveOne(ctx, bson.M{"pluginId": id.String(), "userId": user.String()})
}

func (r *pluginRepo) Versions(ctx context.Context, id plugin.ID) ([]*plugin.Version, error) {
	var c mongox.SliceConsumer[mongodoc.PluginVersionDocument]
	if err := r.pluginVersionClient().Find(ctx, bson.M{"pluginId": id.String()}, &c); err != nil {
		return nil, err
	}
	var vs []*plugin.Version
	for _, d := range c.Result {
		v, err := d.Model()
		if err != nil {
			return nil, err
		}
		vs = append(vs, v)
	}
	return vs, nil
}

func (r *pluginRepo) UpdateLatest(ctx context.Context, p *plugin.Plugin) (*plugin.Plugin, error) {
	sr := r.pluginVersionClient().Client().FindOne(
		ctx,
		bson.M{"pluginId": p.ID().String(), "active": true},
		options.FindOne().SetSort(bson.D{{Key: "createdAt", Value: -1}}),
	)
	if err := sr.Err(); err != nil {
		if errors.Is(sr.Err(), mongo.ErrNoDocuments) {
			return nil, fmt.Errorf("plugin must have at least one active version")
		}
		return nil, err
	}
	var d mongodoc.PluginVersionDocument
	if err := sr.Decode(&d); err != nil {
		return nil, err
	}
	v, err := d.Model()
	if err != nil {
		return nil, err
	}
	p.SetLatestVersion(&v.PartialVersion)

	if err := r.Save(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

func (r *pluginRepo) List(ctx context.Context, uid id.UserID, param *interfaces.ListPluginParam) ([]*plugin.VersionedPlugin, *usecasex.PageInfo, error) {
	var conditions []bson.M
	conditions = append(conditions, bson.M{
		"publisherId": uid.String(),
	})
	if param.ActiveOnly {
		conditions = append(conditions, bson.M{
			"active": true,
		})
	}
	totalCount, err := r.pluginClient().Count(ctx, toFilter(conditions))
	if err != nil {
		return nil, nil, err
	}

	sort, err := NewSort("CREATEDAT_DESC")
	if err != nil {
		return nil, nil, err
	}
	findOption := options.Find().SetSort(sort.SortOption())
	backward := param.Last != nil && param.First == nil
	requested := param.First
	if backward {
		requested = param.Last
	}
	limit, err := clampPageSize(requested)
	if err != nil {
		return nil, nil, err
	}
	findOption.SetLimit(int64(limit) + 1)
	if backward {
		if param.Before != nil {
			if sc, err := decodeSearchCursor(sort.Key, *param.Before); err == nil {
				conditions = append(conditions, sort.BeforeCondition(sc))
			}
		}
	} else {
		if param.After != nil {
			if sc, err := decodeSearchCursor(sort.Key, *param.After); err == nil {
				conditions = append(conditions, sort.AfterCondition(sc))
			}
		}
	}
	if param.Offset != nil {
		findOption.SetSkip(int64(*param.Offset))
	}
	cur, err := r.pluginClient().Client().Find(ctx, toFilter(conditions), findOption)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		_ = cur.Close(ctx)
	}()

	var ps []*plugin.VersionedPlugin
	for cur.Next(ctx) {
		var doc mongodoc.PluginDocument
		if err := cur.Decode(&doc); err != nil {
			return nil, nil, err
		}
		p, err := doc.Model()
		if err != nil {
			return nil, nil, err
		}
		vp, err := plugin.Versioned(p).Build()
		if err != nil {
			return nil, nil, err
		}
		ps = append(ps, vp)
	}
	if err := cur.Err(); err != nil {
		return nil, nil, err
	}

	hasNextPage := false
	hasPreviousPage := false
	if len(ps) > limit {
		if !backward {
			hasNextPage = true
		}
		if param.Last != nil {
			hasPreviousPage = true
		}
		ps = ps[:limit]
	}
	if param.Last != nil {
		slices.Reverse(ps)
	}
	if len(ps) == 0 {
		return nil, usecasex.EmptyPageInfo(), nil
	}
	startCursor, err := encodeSearchCursor(sort.Key, ps[0])
	if err != nil {
		return nil, nil, err
	}
	endCursor, err := encodeSearchCursor(sort.Key, ps[len(ps)-1])
	if err != nil {
		return nil, nil, err
	}
	return ps, usecasex.NewPageInfo(totalCount, startCursor, endCursor, hasNextPage, hasPreviousPage), nil
}

type searchCursor struct {
	Key interface{} `json:"key"`
	ID  string      `json:"id"`
}

func (c *searchCursor) KeyInt64() int64 {
	switch k := c.Key.(type) {
	case int:
		return int64(k)
	case float64:
		return int64(k)
	case int64:
		return k
	default:
		return 0
	}
}

func (c *searchCursor) IsValidKeyType() bool {
	switch c.Key.(type) {
	case string, int, int64, float64:
		return true
	default:
		return false
	}
}

func (c *searchCursor) Encode() (string, error) {
	if !c.IsValidKeyType() {
		return "", fmt.Errorf("can not encode cursor: %+v", c.Key)
	}
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// maxPageSize bounds how many documents a single Search/List page can request,
// regardless of what the caller asks for. defaultPageSize applies when neither
// first nor last is given at all, since Find with no limit set otherwise
// returns the entire matching collection. A page size of 0 returns an empty
// page, and a negative one is rejected.
const (
	maxPageSize     = 100
	defaultPageSize = 20
)

func clampPageSize(requested *int) (int, error) {
	if requested == nil {
		return defaultPageSize, nil
	}
	if *requested < 0 {
		return 0, interfaces.ErrInvalidPageSize
	}
	if *requested > maxPageSize {
		return maxPageSize, nil
	}
	return *requested, nil
}

func toFilter(conditions []bson.M) bson.M {
	if len(conditions) > 0 {
		return bson.M{
			"$and": conditions,
		}
	} else {
		return bson.M{}
	}
}

func encodeSearchCursor(key string, p *plugin.VersionedPlugin) (*usecasex.Cursor, error) {
	var sc searchCursor
	sc.ID = p.Plugin().ID().String()
	switch key {
	case "name":
		sc.Key = p.Plugin().Name()
	case "publisherId":
		sc.Key = p.Plugin().PublisherID().String()
	case "publishedAt":
		sc.Key = p.Plugin().LatestVersion().PublishedAt().UnixMicro()
	case "createdAt":
		sc.Key = p.Plugin().LatestVersion().CreatedAt().UnixMicro()
	case "downloads":
		sc.Key = p.Plugin().Downloads()
	default:
		return nil, fmt.Errorf("unsupported key: %s", key)
	}
	cur, err := sc.Encode()
	if err != nil {
		return nil, err
	}
	return usecasex.CursorFromRef(&cur), nil
}

func decodeSearchCursor(key, s string) (*searchCursor, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	var sc searchCursor
	if err := json.Unmarshal(b, &sc); err != nil {
		return nil, err
	}
	if !sc.IsValidKeyType() {
		return nil, fmt.Errorf("invalid cursor type")
	}
	if key == "publishedAt" || key == "createdAt" {
		sc.Key = time.UnixMicro(sc.KeyInt64())
	}
	return &sc, nil
}

type Sort struct {
	Key string
	Val int
}

func NewSort(sort string) (*Sort, error) {
	key := ""
	val := 0
	field, order, _ := strings.Cut(sort, "_")
	switch field {
	case "NAME":
		key = "name"
	case "PUBLISHER":
		key = "publisherId"
	case "PUBLISHEDAT":
		key = "publishedAt"
	case "CREATEDAT":
		key = "createdAt"
	case "DOWNLOADS":
		key = "downloads"
	default:
		return nil, fmt.Errorf("unknown field: %s", field)
	}
	switch order {
	case "ASC":
		val = 1
	case "DESC":
		val = -1
	default:
		return nil, fmt.Errorf("unknown order: %s", order)
	}
	return &Sort{Key: key, Val: val}, nil
}

func (s *Sort) SortOption() bson.D {
	return bson.D{{Key: s.Key, Value: s.Val}, {Key: "id", Value: 1}}
}

func (s *Sort) AfterCondition(sc *searchCursor) bson.M {
	return bson.M{
		"$or": bson.A{
			bson.M{"$and": bson.A{bson.M{s.Key: bson.M{"$eq": sc.Key}}, bson.M{"id": bson.M{"$gt": sc.ID}}}},
			bson.M{s.Key: bson.M{s.AfterOp(): sc.Key}},
		},
	}
}

func (s *Sort) BeforeCondition(sc *searchCursor) bson.M {
	return bson.M{
		"$or": bson.A{
			bson.M{"$and": bson.A{bson.M{s.Key: bson.M{"$eq": sc.Key}}, bson.M{"id": bson.M{"$lt": sc.ID}}}},
			bson.M{s.Key: bson.M{s.BeforeOp(): sc.Key}},
		},
	}
}

func (s *Sort) AfterOp() string {
	switch s.Val {
	case 1:
		return "$gt"
	case -1:
		return "$lt"
	}
	panic("unreachable")
}

func (s *Sort) BeforeOp() string {
	switch s.Val {
	case 1:
		return "$lt"
	case -1:
		return "$gt"
	}
	panic("unreachable")
}

func IsDupErr(err error) bool {
	var e mongo.CommandError
	if errors.As(err, &e) {
		return e.HasErrorCode(11000)
	}
	return false
}
