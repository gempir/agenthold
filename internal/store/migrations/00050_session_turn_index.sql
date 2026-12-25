-- +goose Up
-- Where each thread's turns begin and end. ListUnfinishedSessions runs before
-- the server listens and finds cut-off turns from this index alone, without
-- reading the event log. The index has a few entries per turn, so it stays
-- tiny; streamed updates are not in it.
CREATE INDEX agent_session_events_turns ON agent_session_events(session_id, seq, type)
    WHERE type IN ('prompt', 'turn_end');

-- +goose Down
DROP INDEX agent_session_events_turns;
