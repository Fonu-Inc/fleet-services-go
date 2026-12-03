-- One-off repairs that used to run on every dispatch start (they lived inside
-- PostgresJobRepository.EnsureSchema).
--
-- Both statements are idempotent, and neither writes the whole table on a
-- database where it already ran: the first only matches delivered rows with no
-- delivered_at, and the second only rows whose priority is not canonical yet.
-- The priority statement is broader than "legacy rows": its third condition
-- also matches any row whose payload has no priority key, including newer ones,
-- because the repair copies the column value into the payload. That is what the
-- old startup code did on every boot; the migration does it once and the ledger
-- keeps it from running again.

-- +goose Up

-- Jobs delivered before delivered_at existed have no column value, but their
-- payload timeline records when they reached delivered. Take the last matching
-- timeline entry (the same one the Go backfill picks, scanning from the end)
-- and stamp both the column and payload.delivered_at.
--
-- occurred_at is free-form JSON and can hold anything, so only values shaped
-- like a timestamp are used. The CASE is what makes the cast safe: a CASE
-- branch is only evaluated when its condition holds, so no plan can raise on a
-- value the regex rejected. Rows that do not match are skipped and left null,
-- the same way collectDeliveredBackfill skips a timeline entry it cannot
-- decode. A value of the right shape but an impossible date (month 13) still
-- raises, which fails the migration instead of guessing.
--
-- payload.delivered_at is a string built from a timestamptz, i.e. rendered to
-- microseconds, so it can differ by less than 1µs from the RFC3339Nano string
-- Go writes. Readers parse it as a timestamp, so the two agree.
WITH pending AS (
    SELECT
        j.tenant_id,
        j.id,
        CASE
            WHEN (entry.value->>'occurred_at') ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}[T ][0-9]{2}:[0-9]{2}:[0-9]{2}'
                THEN (entry.value->>'occurred_at')::timestamptz
        END AS occurred_at
    FROM dispatch_jobs j
    CROSS JOIN LATERAL (
        SELECT e.value, e.ordinality
        FROM jsonb_array_elements(COALESCE(j.payload->'timeline', '[]'::jsonb))
             WITH ORDINALITY AS e(value, ordinality)
        WHERE e.value->>'type' IN ('job_status_updated', 'driver_status_confirmed')
          AND (
                COALESCE(e.value->'metadata'->>'to_status', '') = 'delivered'
             OR COALESCE(e.value->'metadata'->>'requested_status', '') = 'delivered'
          )
        ORDER BY e.ordinality DESC
        LIMIT 1
    ) entry
    WHERE j.status = 'delivered'
      AND j.delivered_at IS NULL
      AND (entry.value->>'occurred_at') ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}[T ][0-9]{2}:[0-9]{2}:[0-9]{2}'
)
UPDATE dispatch_jobs j
SET delivered_at = p.occurred_at,
    payload = jsonb_set(
        j.payload,
        '{delivered_at}',
        to_jsonb(
            CASE
                WHEN to_char(p.occurred_at AT TIME ZONE 'UTC', 'US') = '000000'
                    THEN to_char(p.occurred_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS') || 'Z'
                ELSE regexp_replace(
                        to_char(p.occurred_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US'),
                        '0+$',
                        ''
                     ) || 'Z'
            END
        ),
        true
    )
FROM pending p
WHERE j.tenant_id = p.tenant_id
  AND j.id = p.id
  AND j.delivered_at IS NULL
  AND p.occurred_at IS NOT NULL;

-- Canonicalise older persisted priority values so the database, API responses
-- and frontend all use the same vocabulary: low, normal, high, urgent.
UPDATE dispatch_jobs
SET
    priority = CASE
        WHEN lower(priority) = 'critical' THEN 'urgent'
        WHEN lower(priority) = 'medium' THEN 'normal'
        ELSE lower(priority)
    END,
    payload = jsonb_set(
        payload,
        '{priority}',
        to_jsonb(
            CASE
                WHEN lower(coalesce(payload->>'priority', '')) = 'critical' THEN 'urgent'
                WHEN lower(coalesce(payload->>'priority', '')) = 'medium' THEN 'normal'
                WHEN coalesce(payload->>'priority', '') = '' THEN CASE
                    WHEN lower(priority) = 'critical' THEN 'urgent'
                    WHEN lower(priority) = 'medium' THEN 'normal'
                    ELSE lower(priority)
                END
                ELSE lower(payload->>'priority')
            END
        ),
        true
    )
WHERE lower(priority) IN ('critical', 'medium')
   OR lower(coalesce(payload->>'priority', '')) IN ('critical', 'medium')
   OR coalesce(payload->>'priority', '') = '';
