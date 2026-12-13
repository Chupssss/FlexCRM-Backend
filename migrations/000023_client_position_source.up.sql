ALTER TABLE clients ADD COLUMN position varchar(150), ADD COLUMN source varchar(150);
CREATE INDEX tasks_company_due ON tasks(company_id,due_at,id);
CREATE INDEX tasks_company_assignee ON tasks(company_id,assignee_id);

-- Repair companies created before registration reliably initialized billing.
-- Keep existing subscriptions, renewal settings and paid periods untouched.
INSERT INTO billing_subscriptions (company_id)
SELECT c.id FROM companies c
WHERE NOT EXISTS (SELECT 1 FROM billing_subscriptions s WHERE s.company_id=c.id)
ON CONFLICT (company_id) DO NOTHING;
