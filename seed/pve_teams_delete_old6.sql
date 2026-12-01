-- Removes ONLY the six teams of the first seed (seed/pve_teams.sql, owner 999000001). Run BEFORE pve_teams_final.sql,
-- (the owner approved replacing them with the 17 final teams). Owner guard: never touches player records. Ratings rows cascade.
BEGIN;
DELETE FROM sake_records WHERE game_id = 3026 AND table_id = 'tbl_main_na' AND owner_id = 999000001 AND record_id IN (638585818, 1210114250, 1399098379, 1669668254, 1917599560, 1984685810);
COMMIT;
