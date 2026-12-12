CREATE INDEX IF NOT EXISTS billing_active_users ON users(company_id) WHERE is_active;
CREATE INDEX IF NOT EXISTS billing_clients ON clients(company_id);
CREATE INDEX IF NOT EXISTS billing_contacts ON contacts(client_id);
CREATE INDEX IF NOT EXISTS billing_pipelines ON pipelines(company_id);

-- Не полагаемся на своевременный запуск фоновой задачи.
CREATE VIEW billing_access AS
WITH latest AS (
 SELECT s.company_id,c.created_at AS registered_at,p.id AS period_id,p.cycle,p.ends_at,
   CASE WHEN p.cycle='TRIAL' THEN p.ends_at
        ELSE p.ends_at + interval '24 hours' END AS expires_at
 FROM billing_subscriptions s JOIN companies c ON c.id=s.company_id LEFT JOIN LATERAL (
   SELECT * FROM billing_periods b WHERE b.company_id=s.company_id
   AND b.starts_at<=now() ORDER BY b.starts_at DESC LIMIT 1
 ) p ON true
)
SELECT *, CASE WHEN period_id IS NULL THEN 'NO_SUBSCRIPTION'
 WHEN now()<ends_at AND cycle='TRIAL' THEN 'TRIAL'
 WHEN now()<ends_at THEN 'ACTIVE'
 WHEN now()<expires_at THEN 'GRACE_PERIOD' ELSE 'EXPIRED' END AS status,
 CASE WHEN period_id IS NULL THEN registered_at + interval '8760 hours'
      WHEN now()>=expires_at THEN expires_at + interval '8760 hours' END AS delete_after
FROM latest;

-- Paid periods retain the agreed limits even if catalog prices change.
CREATE VIEW billing_limits AS
SELECT p.id AS period_id, l.code,
       COALESCE((o.breakdown->'plan'->>'users_limit')::int,l.users_limit) AS users_limit,
       COALESCE((o.breakdown->'plan'->>'clients_limit')::int,l.clients_limit) AS clients_limit,
       COALESCE((o.breakdown->'plan'->>'pipelines_limit')::int,l.pipelines_limit) AS pipelines_limit,
       p.extra_users, p.client_packs, p.extra_pipelines,
       l.extra_user,l.extra_1000_clients,l.extra_pipeline
FROM billing_periods p
JOIN billing_plans l ON l.id=p.plan_id
LEFT JOIN billing_orders o ON o.id=p.order_id;

CREATE FUNCTION billing_deactivate_due(company uuid) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    selected uuid[];
BEGIN
    FOR selected IN
        UPDATE billing_orders o SET deactivated_at=now()
        FROM billing_periods p
        WHERE p.company_id=company AND p.order_id=o.id AND p.starts_at<=now()
          AND o.deactivated_at IS NULL AND cardinality(o.deactivate_users)>0
        RETURNING o.deactivate_users
    LOOP
        UPDATE users SET is_active=false,updated_at=now()
        WHERE company_id=company AND id=ANY(selected) AND role<>'ADMIN' AND is_active;
    END LOOP;
END $$;
