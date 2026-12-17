-- search_requested_at is when an operator last asked for the want to be
-- searched now (wants-search-now). It rate-limits those requests across
-- restarts; scheduled searches never set it.
ALTER TABLE want ADD COLUMN IF NOT EXISTS search_requested_at TIMESTAMPTZ;
