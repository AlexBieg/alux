-- Usage views over alux's local logs. Run: duckdb -init docs/stats.sql -c "FROM spend_by_day"
-- Costs are list prices times ALUX_PRICE_MULTIPLIER (default 1.0) for negotiated rates.

-- getenv returns '' for an unset variable, not NULL.
SET VARIABLE state = coalesce(nullif(getenv('ALUX_STATE'), ''), getenv('HOME') || '/.local/state/alux');
SET VARIABLE price_multiplier = coalesce(TRY_CAST(getenv('ALUX_PRICE_MULTIPLIER') AS DOUBLE), 1.0);

-- USD per million tokens; cache writes are priced from input by TTL below.
CREATE OR REPLACE TEMP TABLE prices AS SELECT * FROM (VALUES
  ('opus',   4.00, 20.00, 0.20),
  ('sonnet', 2.00, 10.00, 0.10),
  ('haiku',  0.10,  0.50, 0.01)
) t(family, input, output, cache_read);

CREATE OR REPLACE TEMP VIEW events AS
SELECT * FROM read_ndjson(getvariable('state') || '/events/*.jsonl', ignore_errors = true, columns = {
  time: 'TIMESTAMPTZ', session: 'VARCHAR', agent: 'VARCHAR', run: 'VARCHAR', turn: 'INTEGER',
  kind: 'VARCHAR', tool: 'VARCHAR', failed: 'BOOLEAN', duration_ms: 'BIGINT',
  model: 'VARCHAR', input_tokens: 'BIGINT', cache_read_tokens: 'BIGINT', cache_write_tokens: 'BIGINT',
  output_tokens: 'BIGINT', stop_reason: 'VARCHAR', latency_ms: 'BIGINT', error: 'VARCHAR',
  rules: 'STRUCT(id VARCHAR, mode VARCHAR)[]'});

CREATE OR REPLACE TEMP VIEW dispatches AS
SELECT * FROM read_ndjson(getvariable('state') || '/dispatches.jsonl', ignore_errors = true, columns = {
  time: 'TIMESTAMPTZ', id: 'VARCHAR', session: 'VARCHAR', agent: 'VARCHAR', model: 'VARCHAR',
  input_tokens: 'BIGINT', cache_read_tokens: 'BIGINT', cache_write_tokens: 'BIGINT',
  output_tokens: 'BIGINT', duration_ms: 'BIGINT', requests: 'BIGINT'});

-- Subagent history from dispatches.jsonl fills the days before the events log existed, so nothing counts twice.
CREATE OR REPLACE TEMP VIEW requests AS
WITH first_event AS (SELECT coalesce(min(time), TIMESTAMPTZ '9999-01-01') AS t FROM events),
merged AS (
  SELECT time, session, agent, model, 'events' AS source, 1 AS n_requests,
         coalesce(input_tokens, 0) AS input_tokens, coalesce(cache_read_tokens, 0) AS cache_read_tokens,
         coalesce(cache_write_tokens, 0) AS cache_write_tokens, coalesce(output_tokens, 0) AS output_tokens,
         stop_reason, latency_ms, error
  FROM events WHERE kind = 'request'
  UNION ALL
  SELECT d.time, d.session, d.agent, d.model, 'dispatches', coalesce(d.requests, 1),
         coalesce(d.input_tokens, 0), coalesce(d.cache_read_tokens, 0),
         coalesce(d.cache_write_tokens, 0), coalesce(d.output_tokens, 0),
         NULL, NULL, NULL
  FROM dispatches d, first_event f WHERE d.time < f.t)
SELECT m.*,
  -- The main session caches for 1h (2x input to write); subagents and side calls use 5m (1.25x).
  (m.input_tokens * p.input + m.cache_read_tokens * p.cache_read
   + m.cache_write_tokens * p.input * CASE WHEN m.agent = 'main' THEN 2.0 ELSE 1.25 END
   + m.output_tokens * p.output) / 1e6 * getvariable('price_multiplier') AS usd
FROM merged m LEFT JOIN prices p ON p.family = regexp_extract(m.model, '(opus|sonnet|haiku)');

CREATE OR REPLACE TEMP VIEW spend_by_day AS
SELECT time::DATE AS day, round(sum(usd), 2) AS usd, sum(n_requests) AS requests,
       round(sum(input_tokens + cache_read_tokens + cache_write_tokens) / 1e6, 1) AS input_mtok,
       round(sum(output_tokens) / 1e6, 2) AS output_mtok
FROM requests GROUP BY 1 ORDER BY 1;

CREATE OR REPLACE TEMP VIEW spend_by_agent AS
SELECT agent, model, round(sum(usd), 2) AS usd, sum(n_requests) AS requests,
       round(100.0 * sum(cache_read_tokens) / nullif(sum(input_tokens + cache_read_tokens + cache_write_tokens), 0), 1) AS cache_hit_pct
FROM requests WHERE time >= now() - INTERVAL 30 DAY GROUP BY 1, 2 ORDER BY usd DESC;

CREATE OR REPLACE TEMP VIEW failed_requests AS
SELECT agent, model, stop_reason, error, count(*) AS n, round(median(latency_ms)) AS median_latency_ms
FROM requests WHERE source = 'events' AND error IS NOT NULL GROUP BY ALL ORDER BY n DESC;

CREATE OR REPLACE TEMP VIEW tools AS
SELECT tool, count(*) AS calls, round(100.0 * count(*) FILTER (WHERE failed) / count(*), 1) AS fail_pct,
       round(median(duration_ms)) AS median_ms, round(quantile_cont(duration_ms, 0.9)) AS p90_ms
FROM events WHERE kind = 'tool' GROUP BY 1 ORDER BY calls DESC;

CREATE OR REPLACE TEMP VIEW rule_holds AS
SELECT r.id AS rule, count(*) AS holds, count(DISTINCT session) AS sessions
FROM events, unnest(rules) AS u(r) WHERE kind = 'hold' GROUP BY 1 ORDER BY holds DESC;

CREATE OR REPLACE TEMP VIEW rule_surfacings AS
SELECT r.id AS rule, r.mode, count(DISTINCT session) AS sessions
FROM events, unnest(rules) AS u(r) WHERE kind = 'rules' GROUP BY 1, 2 ORDER BY sessions DESC;
