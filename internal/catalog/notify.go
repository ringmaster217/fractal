package catalog

// Events for catalog changes (spec section 11.4). They are published after the
// change is committed, with the resource as it is then.

import (
	"context"
	"database/sql"
	"strconv"

	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/events"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func (s *Service) publish(topics []string, typ fractalv1.Event_Type, resourceType, id, libraryID string, payload proto.Message) {
	s.events.Publish(events.Event{
		Topics: topics, Type: typ, ResourceType: resourceType, ResourceID: id, LibraryID: libraryID, Payload: payload,
	})
}

func movieTopics(id string) []string {
	return []string{events.MovieTopic(id), events.TopicCatalogMovies, events.TopicCatalog}
}

func episodeTopics(id string) []string {
	return []string{events.EpisodeTopic(id), events.TopicCatalogTvShows, events.TopicCatalog}
}

var showTopics = []string{events.TopicCatalogTvShows, events.TopicCatalog}

func (s *Service) publishDeleted(topics []string, resourceType, id, libraryID string) {
	s.publish(topics, fractalv1.Event_RESOURCE_DELETED, resourceType, id, libraryID, &fractalv1.ResourceDeletedPayload{Id: id})
}

// publishItem announces a movie or episode as it is now. An episode that is the
// first of its show brings the show with it.
func (s *Service) publishItem(ctx context.Context, typ fractalv1.Event_Type, libraryID, id string) {
	if s.events == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var kind int
		if err := tx.QueryRowContext(ctx, "SELECT kind FROM items WHERE id = ?", id).Scan(&kind); err != nil {
			return err
		}
		if kind == kindMovie {
			m, err := movie(ctx, tx, Everything, fractalv1.CatalogView_BASIC, id)
			if err != nil {
				return err
			}
			s.publish(movieTopics(id), typ, "Movie", id, libraryID, m)
			return nil
		}
		e, err := episode(ctx, tx, Everything, fractalv1.CatalogView_BASIC, "", "", id)
		if err != nil {
			return err
		}
		if typ == fractalv1.Event_RESOURCE_CREATED {
			t, err := show(ctx, tx, Everything, fractalv1.CatalogView_BASIC, e.TvShowId)
			if err != nil {
				return err
			}
			if t.EpisodeCount == 1 {
				s.publish(showTopics, typ, "TvShow", t.Id, libraryID, t)
			}
		}
		s.publish(episodeTopics(id), typ, "Episode", id, libraryID, e)
		return nil
	})
	if err != nil {
		s.log.Debug("announcing an item", "item", id, "error", err) // gone meanwhile
	}
}

// What the scanner does when an item appears, changes or disappears.

func (s *Service) itemAdded(ctx context.Context, libraryID, id string) {
	s.publishItem(ctx, fractalv1.Event_RESOURCE_CREATED, libraryID, id)
}

func (s *Service) itemUpdated(ctx context.Context, libraryID, id string) {
	s.publishItem(ctx, fractalv1.Event_RESOURCE_UPDATED, libraryID, id)
}

func (s *Service) itemRemoved(ctx context.Context, libraryID, id string) {
	if s.events == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	var (
		kind    int
		showID  sql.NullString
		visible sql.NullInt64
	)
	err := s.db.Reader().QueryRowContext(ctx, `SELECT i.kind, e.tv_show_id,
		(SELECT count(*) FROM episodes o JOIN items oi ON oi.id = o.id WHERE o.tv_show_id = e.tv_show_id AND oi.missing_since IS NULL)
		FROM items i LEFT JOIN episodes e ON e.id = i.id WHERE i.id = ?`, id).Scan(&kind, &showID, &visible)
	if err != nil {
		s.log.Debug("announcing a removal", "item", id, "error", err)
		return
	}
	if kind == kindMovie {
		s.publishDeleted(movieTopics(id), "Movie", id, libraryID)
		return
	}
	s.publishDeleted(episodeTopics(id), "Episode", id, libraryID)
	if visible.Int64 == 0 {
		s.publishDeleted(showTopics, "TvShow", showID.String, libraryID)
	}
}

// publishSeason announces a season, which has no topic of its own.
func (s *Service) publishSeason(libraryID string, sn *fractalv1.Season) {
	s.publish(showTopics, fractalv1.Event_RESOURCE_UPDATED, "Season", sn.TvShowId+"/"+strconv.Itoa(int(sn.SeasonNumber)), libraryID, sn)
}
