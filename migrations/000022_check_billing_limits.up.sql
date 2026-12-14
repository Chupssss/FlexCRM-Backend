-- Все способы добавления ресурса сериализуются на строке подписки.
CREATE FUNCTION billing_check_limit() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    company uuid;
    access billing_access%ROWTYPE;
    limits billing_limits%ROWTYPE;
    used bigint;
    capacity bigint;
    price bigint;
    future_capacity bigint;
    excluded_users uuid[];
    resource text;
    error_code text;
BEGIN
    IF TG_TABLE_NAME='contacts' THEN
        SELECT company_id INTO STRICT company FROM clients WHERE id=NEW.client_id;
    ELSE
        company := NEW.company_id;
    END IF;
    PERFORM 1 FROM billing_subscriptions WHERE company_id=company FOR UPDATE;
    IF NOT FOUND THEN
        -- Регистрация первого ADMIN и автономное заполнение тестовых данных.
        -- Рабочие маршруты требуют наличие подписки в middleware.
        RETURN NEW;
    END IF;
    SELECT * INTO STRICT access FROM billing_access WHERE company_id=company;
    IF access.status='NO_SUBSCRIPTION' THEN
        RAISE EXCEPTION 'SUBSCRIPTION_REQUIRED';
    ELSIF access.status='EXPIRED' THEN
        RAISE EXCEPTION 'SUBSCRIPTION_EXPIRED';
    END IF;
    SELECT * INTO STRICT limits FROM billing_limits WHERE period_id=access.period_id;
    IF TG_TABLE_NAME='users' THEN
        resource := 'users';
        error_code := 'USER_LIMIT_EXCEEDED';
        capacity := limits.users_limit::bigint+limits.extra_users;
        price := limits.extra_user;
        SELECT count(*) INTO used FROM users WHERE company_id=company AND is_active;
        -- Защищаем уже оплаченный переход после пробного периода и отложенное снижение.
        FOR future_capacity,excluded_users IN
            SELECT COALESCE((o.breakdown->'plan'->>'users_limit')::bigint,l.users_limit)+o.extra_users,
                   o.deactivate_users
            FROM billing_orders o JOIN billing_plans l ON l.id=o.plan_id
            WHERE o.company_id=company AND (o.state IN ('SCHEDULED','PENDING')
                  OR EXISTS (SELECT 1 FROM billing_periods p WHERE p.order_id=o.id AND p.starts_at>now()))
        LOOP
            IF NOT (NEW.id=ANY(excluded_users)) AND
               (SELECT count(*) FROM users WHERE company_id=company AND is_active
                AND NOT (id=ANY(excluded_users))) >= future_capacity THEN
                RAISE EXCEPTION 'USER_LIMIT_EXCEEDED'
                    USING DETAIL=json_build_object('resource',resource,'limit',future_capacity,
                        'current',used,'plan',limits.code)::text;
            END IF;
        END LOOP;
    ELSIF TG_TABLE_NAME='pipelines' THEN
        resource := 'pipelines';
        error_code := 'PIPELINE_LIMIT_EXCEEDED';
        capacity := limits.pipelines_limit::bigint+limits.extra_pipelines;
        price := limits.extra_pipeline;
        SELECT count(*) INTO used FROM pipelines WHERE company_id=company;
    ELSE
        resource := 'clients';
        error_code := 'CLIENT_LIMIT_EXCEEDED';
        capacity := limits.clients_limit+1000::bigint*limits.client_packs;
        price := limits.extra_1000_clients;
        SELECT (SELECT count(*) FROM clients WHERE company_id=company) +
               (SELECT count(*) FROM contacts t JOIN clients c ON c.id=t.client_id WHERE c.company_id=company)
        INTO used;
    END IF;
    IF used>=capacity THEN
        RAISE EXCEPTION USING MESSAGE=error_code, DETAIL=json_build_object(
            'resource',resource,'current',used,'limit',capacity,'plan',limits.code,
            'addon_price',price,'currency','RUB','can_purchase_addon',access.status='ACTIVE')::text;
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER billing_user_insert BEFORE INSERT ON users
FOR EACH ROW WHEN (NEW.is_active) EXECUTE FUNCTION billing_check_limit();
CREATE TRIGGER billing_user_activate BEFORE UPDATE OF is_active ON users
FOR EACH ROW WHEN (NEW.is_active AND NOT OLD.is_active) EXECUTE FUNCTION billing_check_limit();
CREATE TRIGGER billing_client_insert BEFORE INSERT ON clients
FOR EACH ROW EXECUTE FUNCTION billing_check_limit();
CREATE TRIGGER billing_contact_insert BEFORE INSERT ON contacts
FOR EACH ROW EXECUTE FUNCTION billing_check_limit();
CREATE TRIGGER billing_pipeline_insert BEFORE INSERT ON pipelines
FOR EACH ROW EXECUTE FUNCTION billing_check_limit();
