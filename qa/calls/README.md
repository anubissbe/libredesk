# LibreDesk calls browser tests

The tests use real LibreDesk sessions, PostgreSQL, Redis and LiveKit. Chromium supplies synthetic camera and microphone input. Each agent and guest uses a separate browser context. The tests use LibreDesk controls for chat and calls and check access from a signed-in nonmember and a guest.

## Run

Start a fresh local LibreDesk instance from this checkout with an installed and upgraded PostgreSQL database named `libredesk_calls_test`. Enable `collaboration.enabled` and `calls.enabled`. Also enable `calls.guests` for the ticket test. Configure the LiveKit service URL for LibreDesk and the signal and ICE addresses for the machine running Chromium.

From the repository root, apply the fixture and install Chromium. Set `CALLS_QA_DSN` to the connection string for the disposable database. Use the same command against PostgreSQL inside its container if the database is container-only.

```sh
psql "$CALLS_QA_DSN" -v ON_ERROR_STOP=1 -f qa/calls/seed.sql
npm ci --prefix qa/calls
npm --prefix qa/calls exec -- playwright install --with-deps chromium
```

The fixture creates four synthetic agents and one synthetic customer with a ticket assigned to the first agent. The browser tests sign in through the regular login form. Use the fixture only in a disposable database.

```sh
CALLS_BASE_URL=http://localhost:9000 npm --prefix qa/calls run smoke
CALLS_BASE_URL=http://localhost:9000 npm --prefix qa/calls run guest
CALLS_BASE_URL=http://localhost:9000 npm --prefix qa/calls run widget
```

Use localhost for HTTP. LibreDesk accepts HTTP agent WebSockets on that development hostname only. Running the guest test separately allows the chat and agent tests to run when guest calling is disabled.

## Results

| Test | Checks |
|---|---|
| Private audio | Create a private chat, send a message, clear its unread badge, accept a call, receive audio in both directions, mute and resume the microphone, and record call history after leaving. |
| Group video | Create a group, join from an online session and a later login, receive video and audio in each browser, disable and re-enable a camera, share a synthetic display, verify a separate screen stream on both receiving clients, send chat during a call, keep media through navigation, leave individually, end as host, and check duration and attendance in history. |
| Member scope | Check that a connected nonmember receives no private WebSocket event, has no group or call entry, and cannot read messages, open the call or obtain a seat. Check that a regular member cannot end the call for everyone. |
| Ticket guest | Invite a guest from an assigned ticket, require admission, receive video and audio, leave, record history and reject the consumed invitation. Verify that the guest cannot access agent chat. |
| Widget audio | Start a new conversation in the real widget, request a call, accept from the agent view, join in a new tab, verify audio in both directions and return to the website chat. |

The runner emits test results on stdout and writes aggregated media counts to `qa/calls/test-results/`. A media check requires matching browser media elements and advancing received RTP bytes and decoded video frames or audio samples for each remote track. The media files contain only counts and playback status.
