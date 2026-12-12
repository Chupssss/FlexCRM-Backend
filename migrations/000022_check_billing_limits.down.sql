DROP TRIGGER IF EXISTS billing_pipeline_insert ON pipelines;
DROP TRIGGER IF EXISTS billing_contact_insert ON contacts;
DROP TRIGGER IF EXISTS billing_client_insert ON clients;
DROP TRIGGER IF EXISTS billing_user_activate ON users;
DROP TRIGGER IF EXISTS billing_user_insert ON users;
DROP FUNCTION IF EXISTS billing_check_limit();
