CREATE TABLE billing_payments (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  company_id uuid NOT NULL,
  order_id uuid NOT NULL,
  provider text NOT NULL,
  external_id text,
  amount bigint NOT NULL CHECK (amount > 0),
  state text NOT NULL CHECK (state IN ('PENDING','SUCCEEDED','FAILED','CANCELED','REVIEW')),
  created_at timestamptz NOT NULL DEFAULT now(),
  paid_at timestamptz,
  FOREIGN KEY(company_id,order_id) REFERENCES billing_orders(company_id,id),
  UNIQUE(provider,external_id),
  CHECK (state <> 'SUCCEEDED' OR paid_at IS NOT NULL)
);
CREATE UNIQUE INDEX billing_payment_active ON billing_payments(order_id)
 WHERE state IN ('PENDING','SUCCEEDED','REVIEW');
CREATE INDEX billing_payment_history ON billing_payments(company_id,created_at DESC,id);
