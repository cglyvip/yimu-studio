CREATE TABLE api_connections (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    base_url TEXT NOT NULL,
    api_key TEXT NOT NULL,
    catalog_path TEXT NOT NULL
);

ALTER TABLE model_configs ADD COLUMN connection_id TEXT REFERENCES api_connections(id) ON DELETE RESTRICT;
ALTER TABLE model_configs ADD COLUMN upstream_model_id TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_model_configs_connection_id ON model_configs(connection_id);
