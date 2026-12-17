// Package mongodb stores raw click events in MongoDB.
package mongodb

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/legalt/rd-linkforge/internal/click"
)

// ClickStore persists click batches and is safe for concurrent use.
type ClickStore struct{ clicks *mongo.Collection }

var _ click.Store = (*ClickStore)(nil)

type document struct {
	Code      string    `bson:"code"`
	At        time.Time `bson:"ts"`
	IPHash    string    `bson:"ip_hash"`
	Referer   string    `bson:"referer"`
	UserAgent string    `bson:"user_agent"`
	Country   string    `bson:"country"`
}

func NewClickStore(db *mongo.Database) *ClickStore {
	return &ClickStore{clicks: db.Collection("clicks")}
}

func (s *ClickStore) EnsureIndexes(ctx context.Context) error {
	_, err := s.clicks.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "code", Value: 1}, {Key: "ts", Value: 1}}},
		{Keys: bson.D{{Key: "ts", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(90 * 24 * 3600)},
	})
	if err != nil {
		return fmt.Errorf("create click indexes: %w", err)
	}
	return nil
}

func (s *ClickStore) Append(ctx context.Context, batch []click.Click) error {
	if len(batch) == 0 {
		return nil
	}
	docs := make([]document, len(batch))
	for i, c := range batch {
		docs[i] = document{
			Code: c.Code, At: c.At, IPHash: c.IPHash,
			Referer: c.Referer, UserAgent: c.UserAgent, Country: c.Country,
		}
	}
	if _, err := s.clicks.InsertMany(ctx, docs); err != nil {
		return fmt.Errorf("append clicks: %w", err)
	}
	return nil
}

// BSON dates have millisecond precision; rounding bounds up preserves [from, to).
func ceilMillis(t time.Time) time.Time {
	return t.Add(time.Millisecond - time.Nanosecond).Truncate(time.Millisecond)
}

func (s *ClickStore) Range(ctx context.Context, code string, w click.Window) ([]click.Click, error) {
	filter := bson.M{"code": code, "ts": bson.M{"$gte": ceilMillis(w.From), "$lt": ceilMillis(w.To)}}
	cur, err := s.clicks.Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "ts", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("find clicks: %w", err)
	}
	var docs []document
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("read clicks: %w", err)
	}
	clicks := make([]click.Click, len(docs))
	for i, d := range docs {
		clicks[i] = click.Click{
			Code: d.Code, At: d.At, IPHash: d.IPHash,
			Referer: d.Referer, UserAgent: d.UserAgent, Country: d.Country,
		}
	}
	return clicks, nil
}
