-- Accounts are mapped by rule: administrators are parents, standard accounts
-- are monitored as the default child. A parent's own choice is never changed
-- by the rule.
--   admin:  NULL until the agent has reported it, then 0 or 1.
--   manual: 1 once a parent mapped or marked the account (or it was set before
--           this migration), 0 while the rule decides.
ALTER TABLE device_accounts ADD COLUMN admin INTEGER;
ALTER TABLE device_accounts ADD COLUMN manual INTEGER NOT NULL DEFAULT 0;

-- Every decision that exists today was made by a parent: keep it.
UPDATE device_accounts SET manual = 1 WHERE profile_id IS NOT NULL OR is_parent = 1;
