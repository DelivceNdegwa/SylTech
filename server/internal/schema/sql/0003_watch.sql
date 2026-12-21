-- syld watching itself and its server (internal/watch): one row a minute kept 30 days, every start and stop, every
-- crash, and every alert sent to Syltech's staff. Small by design: 30 days of minutes is about 43,000 short rows.

CREATE TABLE IF NOT EXISTS syld_metrics (
    at          timestamptz PRIMARY KEY,          -- the minute
    cpu         real NOT NULL,                    -- server CPU busy, % (average over the minute)
    mem_used    bigint NOT NULL,                  -- server memory in use, bytes (most in the minute)
    mem_total   bigint NOT NULL,
    disk_used   bigint NOT NULL,
    disk_total  bigint NOT NULL,
    syld_mem    bigint NOT NULL,                  -- syld's own memory (resident), bytes
    goroutines  integer NOT NULL,
    db_conns    integer NOT NULL,                 -- connections syld holds open to Postgres
    requests    integer NOT NULL,                 -- API requests in the minute
    errors      integer NOT NULL,                 -- of those, answered with a server error (5xx)
    slow        integer NOT NULL                  -- of those, slower than a second
);

CREATE TABLE IF NOT EXISTS syld_runs (
    id          bigserial PRIMARY KEY,
    started_at  timestamptz NOT NULL DEFAULT now(),
    stopped_at  timestamptz,                      -- empty while running, and after a crash
    version     text NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS syld_crashes (
    id          bigserial PRIMARY KEY,
    at          timestamptz NOT NULL DEFAULT now(),
    kind        text NOT NULL,                    -- request | job | stopped
    place       text NOT NULL DEFAULT '',         -- the endpoint or job
    message     text NOT NULL DEFAULT '',
    stack       text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS syld_crashes_at_idx ON syld_crashes (at DESC);

CREATE TABLE IF NOT EXISTS syld_alerts (
    id          bigserial PRIMARY KEY,
    kind        text NOT NULL,                    -- memory | disk | cpu | database | routers | crash
    title       text NOT NULL,
    detail      text NOT NULL DEFAULT '',
    opened_at   timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz
);
-- at most one open alert of each kind; "what's open" is the query every check makes
CREATE UNIQUE INDEX IF NOT EXISTS syld_alerts_open_idx ON syld_alerts (kind) WHERE resolved_at IS NULL;
CREATE INDEX IF NOT EXISTS syld_alerts_opened_idx ON syld_alerts (opened_at DESC);
