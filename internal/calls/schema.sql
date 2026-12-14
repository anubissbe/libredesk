CREATE TABLE IF NOT EXISTS calls (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    thread_id UUID REFERENCES chat_threads(id) ON DELETE CASCADE,
    conversation_id BIGINT REFERENCES conversations(id) ON DELETE CASCADE,
    contact_id BIGINT REFERENCES users(id) ON DELETE SET NULL,
    host_id BIGINT REFERENCES users(id) ON DELETE SET NULL,
    mode TEXT NOT NULL CHECK (mode IN ('audio', 'video')),
    state TEXT NOT NULL CHECK (state IN ('creating','ringing','active','ended','failed')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    ring_until TIMESTAMPTZ,
    connected_at TIMESTAMPTZ,
    alone_since TIMESTAMPTZ,
    failure_since TIMESTAMPTZ,
    unknown_since TIMESTAMPTZ,
    ended_at TIMESTAMPTZ,
    reason TEXT NOT NULL DEFAULT '',
    revision BIGINT NOT NULL DEFAULT 0,
    CHECK (num_nonnulls(thread_id, conversation_id) = 1),
    CHECK ((state IN ('ended','failed')) = (ended_at IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS calls_open_thread ON calls(thread_id) WHERE ended_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS calls_open_ticket ON calls(conversation_id) WHERE ended_at IS NULL;
CREATE INDEX IF NOT EXISTS calls_thread_history ON calls(thread_id, created_at DESC);
-- Keep the room name until the provider confirms deletion, even when a
-- ticket or thread deletion cascades to its calls.
CREATE TABLE IF NOT EXISTS call_rooms (
    room UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    call_id UUID UNIQUE REFERENCES calls(id) ON DELETE SET NULL
);

-- Store an idempotency key even for a start that reused an existing room.
CREATE TABLE IF NOT EXISTS call_requests (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    request_id UUID NOT NULL,
    call_id UUID NOT NULL REFERENCES calls(id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, request_id)
);

-- A row may record an invitation decision, ticket staff access, a current seat
-- or historical participation. Only a non-null session_id occupies capacity.
CREATE TABLE IF NOT EXISTS call_seats (
    call_id UUID NOT NULL REFERENCES calls(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    staff BOOLEAN NOT NULL DEFAULT FALSE,
    declined BOOLEAN NOT NULL DEFAULT FALSE,
    session_id UUID,
    identity UUID,
    reserved_at TIMESTAMPTZ,
    expires_at TIMESTAMPTZ,
    joined_at TIMESTAMPTZ,
    present BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (call_id, user_id),
    CHECK (NOT present OR (session_id IS NOT NULL AND joined_at IS NOT NULL)),
    CHECK (session_id IS NULL OR identity IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS call_one_seat ON call_seats(user_id) WHERE session_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS call_ticket_staff ON call_seats(user_id, call_id) WHERE staff;
