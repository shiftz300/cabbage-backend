CREATE TABLE IF NOT EXISTS parameters (
    component TEXT NOT NULL,
    parameter TEXT NOT NULL,
    value REAL NOT NULL,
    unit TEXT NOT NULL,
    origin TEXT NOT NULL,
    source TEXT NOT NULL,
    UNIQUE(component, parameter, value, unit, origin, source)
);

CREATE TABLE IF NOT EXISTS events (
    run TEXT NOT NULL,
    source TEXT NOT NULL,
    device TEXT NOT NULL,
    seq INTEGER NOT NULL,
    t_ms INTEGER NOT NULL,
    payload TEXT NOT NULL,
    PRIMARY KEY(run, source, device, seq)
);
CREATE INDEX IF NOT EXISTS timeline ON events(run, t_ms, source, device, seq);

CREATE TABLE IF NOT EXISTS signals (
    signal TEXT PRIMARY KEY NOT NULL,
    device TEXT NOT NULL,
    label TEXT NOT NULL,
    unit TEXT NOT NULL,
    kind TEXT NOT NULL,
    availability TEXT NOT NULL,
    description TEXT NOT NULL
);
PRAGMA user_version = 2;
