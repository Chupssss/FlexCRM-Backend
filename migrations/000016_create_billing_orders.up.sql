CREATE TABLE billing_orders (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  company_id uuid NOT NULL REFERENCES billing_subscriptions(company_id),
  revision bigint NOT NULL,
  kind text NOT NULL CHECK (kind IN ('PURCHASE','CHANGE','RENEW')),
  state text NOT NULL DEFAULT 'QUOTED' CHECK (state IN
    ('QUOTED','PENDING','SCHEDULED','APPLIED','CANCELED','FAILED','REVIEW')),
  plan_id uuid NOT NULL REFERENCES billing_plans(id),
  cycle text NOT NULL CHECK (cycle IN ('MONTHLY','YEARLY')),
  extra_users int NOT NULL CHECK (extra_users >= 0),
  client_packs int NOT NULL CHECK (client_packs >= 0),
  extra_pipelines int NOT NULL CHECK (extra_pipelines >= 0),
  deactivated_at timestamptz,
  deactivate_users uuid[] NOT NULL DEFAULT '{}',
  effective_at timestamptz NOT NULL,
  ends_at timestamptz NOT NULL CHECK (ends_at > effective_at),
  due_now bigint NOT NULL CHECK (due_now >= 0),
  recurring bigint NOT NULL CHECK (recurring > 0),
  breakdown jsonb NOT NULL CHECK (jsonb_typeof(breakdown)='object'),
  created_at timestamptz NOT NULL DEFAULT now(),
  confirm_before timestamptz NOT NULL CHECK (confirm_before > created_at),
  UNIQUE(company_id,id)
);
CREATE UNIQUE INDEX billing_one_scheduled ON billing_orders(company_id) WHERE state='SCHEDULED';
CREATE UNIQUE INDEX billing_one_pending ON billing_orders(company_id) WHERE state='PENDING';
