-- 一个 API 连接可以保存多个服务地址，每个地址下可以保存多个 Key（按顺序轮询）。
-- api_connections 里的 base_url / api_key / catalog_path 保留为「首个地址首个 Key」的镜像，
-- 供旧代码与旧备份读取；新代码一律读下面的两张表。
ALTER TABLE api_connections ADD COLUMN preset TEXT NOT NULL DEFAULT '';
ALTER TABLE api_connections ADD COLUMN free_trial_confirmed INTEGER NOT NULL DEFAULT 0 CHECK (free_trial_confirmed IN (0, 1));

CREATE TABLE api_connection_endpoints (
    id TEXT PRIMARY KEY NOT NULL,
    connection_id TEXT NOT NULL REFERENCES api_connections(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    base_url TEXT NOT NULL,
    catalog_path TEXT NOT NULL
);
CREATE INDEX idx_api_connection_endpoints_conn ON api_connection_endpoints(connection_id);

CREATE TABLE api_connection_keys (
    id TEXT PRIMARY KEY NOT NULL,
    endpoint_id TEXT NOT NULL REFERENCES api_connection_endpoints(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    api_key TEXT NOT NULL
);
CREATE INDEX idx_api_connection_keys_endpoint ON api_connection_keys(endpoint_id);

INSERT INTO api_connection_endpoints (id, connection_id, position, base_url, catalog_path)
SELECT 'ep-' || id, id, 0, base_url, catalog_path FROM api_connections;

INSERT INTO api_connection_keys (id, endpoint_id, position, api_key)
SELECT 'key-' || id, 'ep-' || id, 0, api_key FROM api_connections WHERE api_key <> '';
