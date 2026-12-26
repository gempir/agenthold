-- +goose Up
-- Thread search finds messages in an index of the text it can return, instead
-- of reading the whole event log. Package threadsearch fills it in the
-- background; the log stays the truth. Triggers record, in the transaction that
-- changes the log, from where on a thread's log is not indexed (yet): search
-- reads that part from the log itself. So nothing is lost in a crash, nor when
-- an older version of the server, which knows nothing of this, writes events.

-- Rows of thread `num` have ids num<<32 | seq in the two tables below. Rows with
-- seq >= pending_from do not count. NULL: the whole log is indexed.
CREATE TABLE thread_search (
    num          INTEGER PRIMARY KEY AUTOINCREMENT, -- never used again
    session_id   TEXT NOT NULL UNIQUE REFERENCES agent_sessions(id) ON DELETE CASCADE,
    pending_from INTEGER,
    -- Counts changes to events already in the log, so that the indexer notices
    -- one that happens between its reading and its writing.
    edits        INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX thread_search_pending ON thread_search(session_id) WHERE pending_from IS NOT NULL;

-- The events with searchable text. data is NULL when most of it is something
-- else (images): then it is read from the log.
CREATE TABLE thread_search_events (
    id   INTEGER PRIMARY KEY,
    type TEXT NOT NULL,
    data TEXT
);

-- Their text, lowercased, by runs of three characters. Holds no copy of it.
CREATE VIRTUAL TABLE thread_search_text USING fts5(
    body, tokenize='trigram', content='', contentless_delete=1
);
-- The indexer merges in small steps instead: on a cold disk a merge is slow, and
-- other writes wait for it.
INSERT INTO thread_search_text (thread_search_text, rank) VALUES ('automerge', 0);

-- Deleted threads that still have rows in thread_search_text. Removing those is
-- slow, so the indexer does it; without the thread they lead nowhere.
CREATE TABLE thread_search_deleted (
    num INTEGER PRIMARY KEY
);

-- Runs for every streamed event: the condition is all it does, except for the
-- first event after the indexer caught up.
-- +goose StatementBegin
CREATE TRIGGER thread_search_insert AFTER INSERT ON agent_session_events
WHEN NEW.type IN ('prompt', 'update', 'error')
    AND NOT EXISTS (SELECT 1 FROM thread_search WHERE session_id = NEW.session_id AND pending_from <= NEW.seq)
BEGIN
    INSERT INTO thread_search (session_id, pending_from) VALUES (NEW.session_id, NEW.seq)
    ON CONFLICT (session_id) DO UPDATE SET pending_from = NEW.seq;
END;
-- +goose StatementEnd

-- Rows in thread_search_text are slow to remove: by moving pending_from back
-- this leaves them to the indexer. Until then they lead nowhere.
-- Not for the events of a deleted thread: thread_search_thread_delete was first.
-- +goose StatementBegin
CREATE TRIGGER thread_search_delete AFTER DELETE ON agent_session_events
WHEN OLD.type IN ('prompt', 'update', 'error')
    AND EXISTS (SELECT 1 FROM thread_search WHERE session_id = OLD.session_id)
BEGIN
    DELETE FROM thread_search_events
    WHERE id = (SELECT num << 32 | OLD.seq FROM thread_search WHERE session_id = OLD.session_id);
    UPDATE thread_search SET edits = edits + 1, pending_from = MIN(OLD.seq, COALESCE(pending_from, OLD.seq))
    WHERE session_id = OLD.session_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER thread_search_update AFTER UPDATE OF session_id, seq, type, data ON agent_session_events
BEGIN
    DELETE FROM thread_search_events
    WHERE id = (SELECT num << 32 | OLD.seq FROM thread_search WHERE session_id = OLD.session_id);
    UPDATE thread_search SET edits = edits + 1, pending_from = MIN(OLD.seq, COALESCE(pending_from, OLD.seq))
    WHERE session_id = OLD.session_id;
    INSERT INTO thread_search (session_id, pending_from) VALUES (NEW.session_id, NEW.seq)
    ON CONFLICT (session_id) DO UPDATE SET edits = edits + 1,
        pending_from = MIN(NEW.seq, COALESCE(pending_from, NEW.seq));
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER thread_search_session_delete BEFORE DELETE ON agent_sessions
BEGIN
    DELETE FROM thread_search WHERE session_id = OLD.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER thread_search_thread_delete AFTER DELETE ON thread_search
BEGIN
    DELETE FROM thread_search_events WHERE id BETWEEN OLD.num << 32 AND OLD.num << 32 | 0xffffffff;
    INSERT INTO thread_search_deleted (num) VALUES (OLD.num);
END;
-- +goose StatementEnd

-- Every thread starts out not indexed. This does not read the event log.
INSERT INTO thread_search (session_id, pending_from) SELECT id, 0 FROM agent_sessions;

-- +goose Down
DROP TRIGGER thread_search_insert;
DROP TRIGGER thread_search_delete;
DROP TRIGGER thread_search_update;
DROP TRIGGER thread_search_session_delete;
DROP TABLE thread_search;
DROP TABLE thread_search_events;
DROP TABLE thread_search_text;
DROP TABLE thread_search_deleted;
