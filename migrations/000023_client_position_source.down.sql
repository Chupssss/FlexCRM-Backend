DROP INDEX IF EXISTS tasks_company_assignee;
DROP INDEX IF EXISTS tasks_company_due;
ALTER TABLE clients DROP COLUMN source, DROP COLUMN position;

-- Backfilled subscriptions are retained: they may have acquired paid periods.
