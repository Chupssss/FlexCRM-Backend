CREATE TABLE billing_plans (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code text NOT NULL CHECK (code IN ('START','TEAM','BUSINESS')),
  users_limit int NOT NULL CHECK (users_limit > 0),
  clients_limit int NOT NULL CHECK (clients_limit > 0),
  pipelines_limit int NOT NULL CHECK (pipelines_limit > 0),
  monthly bigint NOT NULL CHECK (monthly > 0),
  extra_user bigint NOT NULL CHECK (extra_user > 0),
  extra_1000_clients bigint NOT NULL CHECK (extra_1000_clients > 0),
  extra_pipeline bigint NOT NULL CHECK (extra_pipeline > 0),
  UNIQUE (code)
);
INSERT INTO billing_plans(code,users_limit,clients_limit,pipelines_limit,monthly,extra_user,extra_1000_clients,extra_pipeline)
VALUES ('START',3,1000,5,99000,39000,29000,19000),
       ('TEAM',10,10000,10,249000,29000,19000,15000),
       ('BUSINESS',30,50000,20,499000,19000,10000,10000);
