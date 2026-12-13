DROP INDEX IF EXISTS tasks_company_assignee;
DROP INDEX IF EXISTS tasks_company_due;

-- Backfilled subscriptions are retained: they may have acquired paid periods.
