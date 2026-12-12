CREATE TABLE billing_requests (
  company_id uuid NOT NULL REFERENCES billing_subscriptions(company_id),
  request_key uuid NOT NULL,
  operation text NOT NULL,
  body_hash text NOT NULL,
  http_status smallint NOT NULL CHECK(http_status BETWEEN 200 AND 599),
  response jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY(company_id,request_key)
);
