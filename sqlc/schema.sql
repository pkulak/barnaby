CREATE TABLE IF NOT EXISTS sent_messages (
    conversation_id TEXT NOT NULL,
    message_id      TEXT NOT NULL,
    text            TEXT NOT NULL,
    PRIMARY KEY (conversation_id, message_id)
);

CREATE TABLE IF NOT EXISTS attachments (
    ref      TEXT PRIMARY KEY NOT NULL,
    room_id  TEXT NOT NULL,
    event_id TEXT NOT NULL,
    UNIQUE (room_id, event_id)
);

CREATE TABLE IF NOT EXISTS room_history (
    id              INTEGER PRIMARY KEY,
    conversation_id TEXT NOT NULL,
    message_id      TEXT NOT NULL,
    sender          TEXT NOT NULL,
    is_bot          BOOLEAN NOT NULL,
    text            TEXT NOT NULL,
    sent_at         INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS room_history_by_room ON room_history (conversation_id, id);

CREATE TRIGGER IF NOT EXISTS trim_room_history AFTER INSERT ON room_history
BEGIN
    DELETE FROM room_history WHERE id IN (
        SELECT id FROM room_history WHERE conversation_id = NEW.conversation_id
        ORDER BY id DESC LIMIT -1 OFFSET 20
    );
END;

-- A pod can sleep between automatic rotation and the next chat turn.
CREATE TABLE IF NOT EXISTS chat_rotation (pending INTEGER PRIMARY KEY CHECK (pending = 1));

CREATE TABLE IF NOT EXISTS reminders (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    fire_at  TEXT NOT NULL,  -- ISO 8601 UTC
    prompt   TEXT NOT NULL
    -- no index on fire_at: DueReminders wraps it in datetime() so an index
    -- would be unused, and rows are deleted on fire so the table stays tiny
);

CREATE TABLE IF NOT EXISTS recurring_reminders (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    cron      TEXT NOT NULL,  -- five-field cron expression
    timezone  TEXT NOT NULL,  -- IANA timezone name
    end_at    TEXT,           -- optional ISO 8601 timestamp with offset
    prompt    TEXT NOT NULL,
    state     TEXT            -- optional JSON object
);

CREATE TABLE IF NOT EXISTS inbox (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    priority        INTEGER NOT NULL DEFAULT 2,  -- legacy ordering metadata
    source          TEXT    NOT NULL,             -- "user", "room_context", "trigger", "compact", "voice", "voice_compact", or "mcp"
    content         TEXT    NOT NULL DEFAULT '',
    reply_to        TEXT    NOT NULL DEFAULT '',  -- Matrix event ID to reply to
    conversation_id TEXT    NOT NULL DEFAULT '',  -- Matrix room ID for routing replies
    message_id      TEXT    NOT NULL DEFAULT '',  -- incoming Matrix event ID
    is_group        BOOLEAN NOT NULL DEFAULT FALSE,
    claimed_at      TEXT    NOT NULL DEFAULT '',  -- set while a background worker is handling a trigger
    created_at      TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
