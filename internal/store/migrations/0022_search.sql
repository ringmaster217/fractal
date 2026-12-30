-- +goose Up
-- The titles the metadata provider knows a title by besides its own.
ALTER TABLE movies ADD COLUMN alternate_titles TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(alternate_titles));
ALTER TABLE tv_shows ADD COLUMN alternate_titles TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(alternate_titles));

-- What the search index has to read again: the key of a document, which is the
-- ID of a movie, show, episode or person, or "{show}/{season}". Triggers fill
-- it, so that no way of changing the catalog can be forgotten.
CREATE TABLE search_changes (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    key TEXT NOT NULL UNIQUE
) STRICT;

CREATE VIEW search_touched AS SELECT key FROM search_changes;
-- +goose StatementBegin
CREATE TRIGGER search_touch INSTEAD OF INSERT ON search_touched WHEN NEW.key IS NOT NULL BEGIN
    DELETE FROM search_changes WHERE key = NEW.key;
    INSERT INTO search_changes (key) VALUES (NEW.key);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_movies_insert AFTER INSERT ON movies BEGIN
    INSERT INTO search_touched VALUES (NEW.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_movies_update AFTER UPDATE ON movies BEGIN
    INSERT INTO search_touched VALUES (NEW.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_movies_delete AFTER DELETE ON movies BEGIN
    INSERT INTO search_touched VALUES (OLD.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_items_update AFTER UPDATE OF missing_since, file_path, library_id ON items BEGIN
    INSERT INTO search_touched VALUES (NEW.id);
    INSERT INTO search_touched SELECT tv_show_id FROM episodes WHERE id = NEW.id;
    INSERT INTO search_touched SELECT tv_show_id || '/' || season_number FROM episodes WHERE id = NEW.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_shows_insert AFTER INSERT ON tv_shows BEGIN
    INSERT INTO search_touched VALUES (NEW.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_shows_update AFTER UPDATE ON tv_shows BEGIN
    INSERT INTO search_touched VALUES (NEW.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_shows_delete AFTER DELETE ON tv_shows BEGIN
    INSERT INTO search_touched VALUES (OLD.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_seasons_insert AFTER INSERT ON seasons BEGIN
    INSERT INTO search_touched VALUES (NEW.tv_show_id || '/' || NEW.season_number);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_seasons_update AFTER UPDATE ON seasons BEGIN
    INSERT INTO search_touched VALUES (NEW.tv_show_id || '/' || NEW.season_number);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_seasons_delete AFTER DELETE ON seasons BEGIN
    INSERT INTO search_touched VALUES (OLD.tv_show_id || '/' || OLD.season_number);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_episodes_insert AFTER INSERT ON episodes BEGIN
    INSERT INTO search_touched VALUES (NEW.id);
    INSERT INTO search_touched VALUES (NEW.tv_show_id);
    INSERT INTO search_touched VALUES (NEW.tv_show_id || '/' || NEW.season_number);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_episodes_update AFTER UPDATE ON episodes BEGIN
    INSERT INTO search_touched VALUES (NEW.id);
    INSERT INTO search_touched VALUES (OLD.tv_show_id);
    INSERT INTO search_touched VALUES (OLD.tv_show_id || '/' || OLD.season_number);
    INSERT INTO search_touched VALUES (NEW.tv_show_id);
    INSERT INTO search_touched VALUES (NEW.tv_show_id || '/' || NEW.season_number);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_episodes_delete AFTER DELETE ON episodes BEGIN
    INSERT INTO search_touched VALUES (OLD.id);
    INSERT INTO search_touched VALUES (OLD.tv_show_id);
    INSERT INTO search_touched VALUES (OLD.tv_show_id || '/' || OLD.season_number);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_people_insert AFTER INSERT ON people BEGIN
    INSERT INTO search_touched VALUES (NEW.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_people_update AFTER UPDATE ON people BEGIN
    INSERT INTO search_touched VALUES (NEW.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_people_delete AFTER DELETE ON people BEGIN
    INSERT INTO search_touched VALUES (OLD.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_credits_insert AFTER INSERT ON credits BEGIN
    INSERT INTO search_touched VALUES (coalesce(NEW.item_id, NEW.tv_show_id || coalesce('/' || NEW.season_number, '')));
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_credits_update AFTER UPDATE ON credits BEGIN
    INSERT INTO search_touched VALUES (coalesce(OLD.item_id, OLD.tv_show_id || coalesce('/' || OLD.season_number, '')));
    INSERT INTO search_touched VALUES (coalesce(NEW.item_id, NEW.tv_show_id || coalesce('/' || NEW.season_number, '')));
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_credits_delete AFTER DELETE ON credits BEGIN
    INSERT INTO search_touched VALUES (coalesce(OLD.item_id, OLD.tv_show_id || coalesce('/' || OLD.season_number, '')));
END;
-- +goose StatementEnd
-- The index holds the path of each result's picture, for suggestions.
-- +goose StatementBegin
CREATE TRIGGER search_images_insert AFTER INSERT ON image_uses BEGIN
    INSERT INTO search_touched VALUES (NEW.owner);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_images_update AFTER UPDATE ON image_uses BEGIN
    INSERT INTO search_touched VALUES (NEW.owner);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_images_delete AFTER DELETE ON image_uses BEGIN
    INSERT INTO search_touched VALUES (OLD.owner);
END;
-- +goose StatementEnd
