CREATE TABLE billing_subscriptions (
  company_id uuid PRIMARY KEY REFERENCES companies(id),
  auto_renew boolean NOT NULL DEFAULT false,
  renewal_method_ref text, -- непрозрачный идентификатор провайдера
  revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0),
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK (NOT auto_renew OR renewal_method_ref IS NOT NULL)
);
-- Инициализация тестовых компаний.
INSERT INTO billing_subscriptions(company_id) SELECT id FROM companies;
