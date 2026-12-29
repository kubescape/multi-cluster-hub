-- Times are Unix milliseconds in UTC.
-- The empty string stands for the core API group and for "no namespace".

CREATE TABLE clusters (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL UNIQUE,
    created_at    BIGINT NOT NULL,
    last_seen     BIGINT,
    connection_id TEXT,
    -- The cluster's own reconciliation interval in milliseconds. NULL uses the hub's default.
    pass_interval BIGINT
);

CREATE TABLE credentials (
    cluster_id      TEXT PRIMARY KEY,
    access_key_hash TEXT NOT NULL,
    issued_at       BIGINT NOT NULL
);

CREATE TABLE settings (
    name  TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- Custom compliance frameworks. name_key is the name in lower case: a name is unique in any case.
CREATE TABLE frameworks (
    name_key    TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    description TEXT NOT NULL,
    -- A JSON array of control IDs.
    control_ids TEXT NOT NULL,
    created_at  BIGINT NOT NULL,
    updated_at  BIGINT NOT NULL
);

-- The regolibrary catalogue loaded at run time: at most one row, so that every hub process scores with it.
CREATE TABLE catalogue (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    -- Grows with every replacement: a process that sees another generation reads the row again.
    generation BIGINT NOT NULL,
    version    TEXT NOT NULL,
    url        TEXT NOT NULL,
    loaded_at  BIGINT NOT NULL,
    -- The catalogue in the format of the bundled one.
    data       TEXT NOT NULL
);

CREATE TABLE objects (
    cluster_id       TEXT NOT NULL,
    api_group        TEXT NOT NULL,
    api_version      TEXT NOT NULL,
    resource         TEXT NOT NULL,
    namespace        TEXT NOT NULL,
    name             TEXT NOT NULL,
    checksum         TEXT NOT NULL,
    resource_version TEXT NOT NULL,
    synced_at        BIGINT NOT NULL,
    blob_id          TEXT NOT NULL,
    PRIMARY KEY (cluster_id, api_group, api_version, resource, namespace, name)
);

-- The tables below hold the fields that the pages query, copied out of synced objects.
-- Each row repeats the key of the object it came from. There are no foreign keys:
-- the code that deletes an object also deletes its rows here.

-- From VulnerabilityManifestSummary: one row per workload container.
CREATE TABLE vuln_summaries (
    cluster_id             TEXT NOT NULL,
    api_group              TEXT NOT NULL,
    api_version            TEXT NOT NULL,
    resource               TEXT NOT NULL,
    namespace              TEXT NOT NULL,
    name                   TEXT NOT NULL,
    workload_namespace     TEXT NOT NULL,
    workload_kind          TEXT NOT NULL,
    workload_name          TEXT NOT NULL,
    container              TEXT NOT NULL,
    image                  TEXT NOT NULL,
    -- The full lists that the summary refers to. Empty when it names none.
    all_ref_namespace      TEXT NOT NULL,
    all_ref_name           TEXT NOT NULL,
    relevant_ref_namespace TEXT NOT NULL,
    relevant_ref_name      TEXT NOT NULL,
    critical_all           BIGINT NOT NULL,
    critical_relevant      BIGINT NOT NULL,
    high_all               BIGINT NOT NULL,
    high_relevant          BIGINT NOT NULL,
    medium_all             BIGINT NOT NULL,
    medium_relevant        BIGINT NOT NULL,
    low_all                BIGINT NOT NULL,
    low_relevant           BIGINT NOT NULL,
    negligible_all         BIGINT NOT NULL,
    negligible_relevant    BIGINT NOT NULL,
    unknown_all            BIGINT NOT NULL,
    unknown_relevant       BIGINT NOT NULL,
    PRIMARY KEY (cluster_id, api_group, api_version, resource, namespace, name)
);

CREATE INDEX vuln_summaries_workload ON vuln_summaries (workload_name);

-- From WorkloadConfigurationScanSummary: one row per scanned resource.
CREATE TABLE config_scan_summaries (
    cluster_id           TEXT NOT NULL,
    api_group            TEXT NOT NULL,
    api_version          TEXT NOT NULL,
    resource             TEXT NOT NULL,
    namespace            TEXT NOT NULL,
    name                 TEXT NOT NULL,
    workload_api_group   TEXT NOT NULL,
    workload_api_version TEXT NOT NULL,
    workload_namespace   TEXT NOT NULL,
    workload_kind        TEXT NOT NULL,
    workload_name        TEXT NOT NULL,
    critical             BIGINT NOT NULL,
    high                 BIGINT NOT NULL,
    medium               BIGINT NOT NULL,
    low                  BIGINT NOT NULL,
    unknown              BIGINT NOT NULL,
    PRIMARY KEY (cluster_id, api_group, api_version, resource, namespace, name)
);

CREATE INDEX config_scan_summaries_workload ON config_scan_summaries (workload_name);

-- From WorkloadConfigurationScanSummary: one row per control of a scanned resource.
CREATE TABLE config_scan_controls (
    cluster_id   TEXT NOT NULL,
    api_group    TEXT NOT NULL,
    api_version  TEXT NOT NULL,
    resource     TEXT NOT NULL,
    namespace    TEXT NOT NULL,
    name         TEXT NOT NULL,
    control_id   TEXT NOT NULL,
    severity     TEXT NOT NULL,
    score_factor DOUBLE PRECISION NOT NULL,
    status       TEXT NOT NULL,
    sub_status   TEXT NOT NULL,
    info         TEXT NOT NULL,
    PRIMARY KEY (cluster_id, api_group, api_version, resource, namespace, name, control_id)
);
