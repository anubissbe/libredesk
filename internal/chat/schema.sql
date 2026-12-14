CREATE TABLE IF NOT EXISTS chat_threads (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    kind TEXT NOT NULL CHECK (kind IN ('direct', 'group')),
    title TEXT NOT NULL DEFAULT '',
    direct_low BIGINT REFERENCES users(id) ON DELETE CASCADE,
    direct_high BIGINT REFERENCES users(id) ON DELETE CASCADE,
    last_seq BIGINT NOT NULL DEFAULT 0 CHECK (last_seq >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (direct_low, direct_high),
    CHECK (
        (kind = 'group' AND char_length(title) BETWEEN 1 AND 120
            AND direct_low IS NULL AND direct_high IS NULL)
        OR (kind = 'direct' AND title = '' AND direct_low IS NOT NULL
            AND direct_high IS NOT NULL AND direct_low < direct_high)
    )
);

-- Each rejoin starts a new period. Both sequence boundaries are inclusive.
CREATE TABLE IF NOT EXISTS chat_memberships (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    thread_id UUID NOT NULL REFERENCES chat_threads(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role IN ('admin', 'member')),
    joined_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    joined_seq BIGINT NOT NULL CHECK (joined_seq > 0),
    read_seq BIGINT NOT NULL CHECK (read_seq >= joined_seq - 1),
    left_at TIMESTAMPTZ,
    left_seq BIGINT,
    CHECK ((left_at IS NULL) = (left_seq IS NULL)),
    CHECK (left_seq >= read_seq)
);
CREATE UNIQUE INDEX IF NOT EXISTS chat_memberships_current
    ON chat_memberships(thread_id, user_id) WHERE left_at IS NULL;
CREATE INDEX IF NOT EXISTS chat_memberships_user ON chat_memberships(user_id, thread_id);

CREATE TABLE IF NOT EXISTS chat_messages (
    thread_id UUID NOT NULL REFERENCES chat_threads(id) ON DELETE CASCADE,
    seq BIGINT NOT NULL CHECK (seq > 0),
    author_id BIGINT REFERENCES users(id) ON DELETE SET NULL,
    client_msg_id UUID NOT NULL,
    body TEXT NOT NULL CHECK (char_length(body) BETWEEN 1 AND 8000),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (thread_id, seq),
    UNIQUE (thread_id, author_id, client_msg_id)
);
