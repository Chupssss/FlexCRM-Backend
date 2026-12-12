-- Test schemas share one extension installation.
SELECT pg_advisory_xact_lock(hashtext('FlexCRM.btree_gist'));
CREATE EXTENSION IF NOT EXISTS btree_gist WITH SCHEMA public;

CREATE TABLE billing_periods (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  company_id uuid NOT NULL REFERENCES billing_subscriptions(company_id),
  order_id uuid UNIQUE,
  FOREIGN KEY(company_id,order_id) REFERENCES billing_orders(company_id,id),
  plan_id uuid NOT NULL REFERENCES billing_plans(id),
  cycle text NOT NULL CHECK (cycle IN ('TRIAL','MONTHLY','YEARLY')),
  extra_users int NOT NULL DEFAULT 0 CHECK(extra_users >= 0),
  client_packs int NOT NULL DEFAULT 0 CHECK(client_packs >= 0),
  extra_pipelines int NOT NULL DEFAULT 0 CHECK(extra_pipelines >= 0),
  cycle_start timestamptz NOT NULL,
  starts_at timestamptz NOT NULL,
  ends_at timestamptz NOT NULL,
  CHECK (cycle_start <= starts_at AND starts_at < ends_at),
  CHECK ((cycle='TRIAL') = (order_id IS NULL)),
  CHECK (cycle <> 'TRIAL' OR
    (cycle_start=starts_at AND ends_at=starts_at+interval '336 hours'
    AND extra_users=0 AND client_packs=0 AND extra_pipelines=0)),
  EXCLUDE USING gist (company_id WITH =, tstzrange(starts_at,ends_at,'[)') WITH &&)
);
CREATE UNIQUE INDEX billing_trial_once ON billing_periods(company_id) WHERE cycle='TRIAL';
CREATE INDEX billing_period_lookup ON billing_periods(company_id,starts_at DESC);
