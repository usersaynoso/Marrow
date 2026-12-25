-- Which version of Marrow made each change, so that an older one started on
-- this database can say which version is needed. Empty for the changes made
-- before this was recorded. The last version to open the database is kept in
-- settings, under "app.last_version".
ALTER TABLE schema_migrations ADD COLUMN app_version TEXT NOT NULL DEFAULT '';
