-- Rows for every table of schema 3 (Marrow v0.1.0), as someone using it would
-- have. The file name is the lowest schema the rows fit; the ones for later
-- tables are in the files beside this one, and internal/testutil/olddb.go
-- adds whichever a release had.
--
-- The password hash (a-long-password) and the sealed values (they hold
-- "upgrade-secret") were made by v0.1.6's own code, with the test key in
-- olddb.go. The session token is "upgrade-session-token" and the API key is
-- "mrw_upgrade-api-key".

INSERT INTO settings (key, value) VALUES
  ('auth', '{"lan_trust":false,"trusted_proxies":["10.0.0.0/8"],"argon2":{"memory_kib":8192,"time":1,"threads":1},"session_days":30}'),
  ('downloads', '{"stall_minutes":45,"max_retries":2,"min_seeders":3}'),
  ('files', '{"trash_days":21}'),
  ('requests', '{"default_quota":5,"default_quota_days":7}'),
  ('backups', '{"enabled":true,"interval_hours":12,"keep":4,"include_key":false}'),
  ('subtitles', '{"enabled":true,"languages":["en","fr"],"min_score":60}'),
  ('metadata', '{"tmdb_api_key_enc":"mrw1:kkelndtv6GlEgOJZDtZlv+UGyU8L6XSodWn3iejNMZaSsGircmAb9vzsIU08n/vNDwhzuK2/tZ1kUh1J.J93kaxaEjgJbMXyjCpMvJpKIWw+VlX1Z6i1Df4HccTm0L84tdltBO34Q","language":"en-GB","region":"GB"}'),
  ('library.defaults', '{"movie":{"preset_id":1,"storage_backend_id":1,"root_path":"/media/films"},"tv":{"preset_id":1,"storage_backend_id":1,"root_path":"/media/tv"}}'),
  ('presets.seeded', 'true');

INSERT INTO users (id, username, display_name, role, password_hash_argon2id, theme_mode, request_quota, created_at, updated_at) VALUES
  (1, 'admin', 'Admin', 'admin', '$argon2id$v=19$m=8192,t=1,p=1$ZRmnNnHQ2e+PRQaXhMmXdA$imkFLeKcjRC48rU5eWsJ1LzHkj6KWoynBqF/KQYfKz0', 'dark', NULL, 1766000000, 1766000000),
  (2, 'child', 'Zoë', 'requester', '$argon2id$v=19$m=8192,t=1,p=1$ZRmnNnHQ2e+PRQaXhMmXdA$imkFLeKcjRC48rU5eWsJ1LzHkj6KWoynBqF/KQYfKz0', 'auto', 3, 1766000100, 1766000100);
INSERT INTO sessions (id, user_id, ip, user_agent, created_at, last_seen_at, expires_at) VALUES ('8520ba3846e1be507898da54b1c5fc4f4d73bf43c2cfc49158ec173fe154ce4f', 1, '192.168.1.4', 'Firefox', 1766000000, 1766000000, 4102444800);
INSERT INTO api_keys (id, user_id, name, key_hash, key_prefix, scope, created_at) VALUES (1, 1, 'Seerr', 'd68c70d0fa2cb3a4ca3dd12370a1f792fa144cd4a0c259b0a69e468ba31b4199', 'mrw_upgr', 'admin', 1766000000);
INSERT INTO audit_log (user_id, actor, action, target, details, ip, created_at) VALUES (1, 'admin', 'user.create', 'child', '{"role":"requester"}', '192.168.1.4', 1766000100);

INSERT INTO portal_tiles (id, title, url, category, position) VALUES (1, 'Router', 'http://192.168.1.1', 'Network', 1);
INSERT INTO storage_backends (id, name, kind, config_enc, enabled, created_at) VALUES (1, 'This server', 'local', '', 1, 1766000000), (2, 'NAS', 'webdav', 'mrw1:M7A9sRFtgXfpZBBHmHIPTYiv124PmJ7InVuSsieOpOhrXCZcLMEk9l1FAobboltQpKKUrHGbQgpHT+bG.YS+JaE6ZnKe+AILNegCRt2xLX5al0BPaEEcKO2yt1iyeeSr+y8gDUX3k/nmQ1DwTBroBijL2nAHqNwAyzWiE4DrQPcYhCV/9UwLnoYS24pS5voFqKjO/JE8Ts8wws9XoOUbd', 0, 1766000000);
INSERT INTO root_folders (id, storage_backend_id, path, media_type) VALUES (1, 1, '/media/films', 'movie'), (2, 1, '/media/tv', 'tv');
INSERT INTO presets (id, name, is_builtin, max_gb_per_hour, hard_blocks_json, tie_breakers_json, created_at, updated_at) VALUES (1, 'My own preset', 0, 2.5, '{"cam":true}', '{"size":"smallest"}', 1766000000, 1766000000);
INSERT INTO preset_ladder_steps (preset_id, position, resolution, source) VALUES (1, 0, 720, 'webdl'), (1, 1, 1080, 'webdl');

INSERT INTO media_items (id, media_type, tmdb_id, tvdb_id, imdb_id, title, original_title, original_language, sort_title, year, runtime_seconds, release_date, storage_backend_id, root_path, folder, preset_id, monitored, status, added_at, updated_at, aliases_json, genres_json, added_by) VALUES
  (1, 'movie', 603, NULL, 'tt0133093', 'The Matrix', 'The Matrix', 'en', 'matrix', 1999, 8160, '1999-03-31', 1, '/media/films', 'The Matrix (1999)', 1, 1, 'available', 1766000000, 1766000000, '["Die Matrix"]', '["Action"]', 1),
  (2, 'tv', 1396, 81189, 'tt0903747', 'Breaking Bad', 'Breaking Bad', 'en', 'breaking bad', 2008, 2820, '2008-01-20', 1, '/media/tv', 'Breaking Bad', 1, 1, 'partial', 1766000000, 1766000000, '[]', '["Drama"]', 1),
  (3, 'movie', 194, NULL, 'tt0211915', 'Le Fabuleux Destin d''Amélie Poulain', '', 'fr', 'amelie', 2001, 7320, '2001-04-25', 1, '/media/films', 'Amélie (2001)', 1, 0, 'wanted', 1766000000, 1766000000, '[]', '[]', NULL);
INSERT INTO seasons (id, media_item_id, season_number, title, monitored) VALUES (1, 2, 0, 'Specials', 0), (2, 2, 1, 'Season 1', 1);
INSERT INTO episodes (id, media_item_id, season_id, season_number, episode_number, title, air_date, runtime_seconds, monitored, status) VALUES
  (1, 2, 2, 1, 1, 'Pilot', '2008-01-20', 3480, 1, 'available'),
  (2, 2, 2, 1, 2, 'Cat''s in the Bag...', '2008-01-27', 2880, 1, 'wanted'),
  (3, 2, 1, 0, 1, 'Good Cop / Bad Cop', '2009-02-17', 180, 0, 'wanted');
INSERT INTO media_files (id, media_item_id, episode_id, storage_backend_id, storage_key, size_bytes, container, codec, resolution, source, release_title, duration_seconds, created_at) VALUES
  (1, 1, NULL, 1, '/media/films/The Matrix (1999)/The Matrix (1999).mkv', 4000000000, 'mkv', 'hevc', 1080, 'bluray', 'The.Matrix.1999.1080p.BluRay.x265-GRP', 8160, 1766000000),
  (2, 2, 1, 1, '/media/tv/Breaking Bad/Season 01/S01E01.mkv', 900000000, 'mkv', 'h264', 1080, 'webdl', 'Breaking.Bad.S01E01.1080p.WEB-DL-GRP', 3480, 1766000000);
INSERT INTO subtitle_tracks (id, media_file_id, language, origin, storage_key, offset_ms, created_at) VALUES (1, 1, 'en', 'sidecar', '/media/films/The Matrix (1999)/The Matrix (1999).en.srt', 250, 1766000000);

INSERT INTO media_requests (id, user_id, media_type, tmdb_id, title, year, seasons_json, status, media_item_id, created_at) VALUES (1, 2, 'tv', 1396, 'Breaking Bad', 2008, '[1]', 'approved', 2, 1766000200), (2, 2, 'movie', 27205, 'Inception', 2010, '[]', 'pending', NULL, 1766000300);
INSERT INTO import_lists (id, name, kind, config_enc, media_type, preset_id, storage_backend_id, root_path, enabled, last_sync_at, last_added, last_seen) VALUES (1, 'Watchlist', 'trakt', 'mrw1:i+JlsPDpulP/gFNXTMg93cTWXdLBV7CTC43w+6tKXrgYNoHpHG9t3eTrrqlrKjNZyoZltv4zSQkz4+1S.rdDtpmJL0yDAtUFxS5WHMiSpca/iiUEyDV2xP14NAjd+MjDVNPaVjCSmjT/hJwvaal8vWQ86ak0', 'movie', 1, 1, '/media/films', 0, 1766000000, 2, 40);
INSERT INTO exclusions (id, media_type, tmdb_id, title, year, reason, created_at) VALUES (1, 'movie', 550, 'Fight Club', 1999, 'removed', 1766000000);

INSERT INTO indexers (id, name, protocol, url, config_enc, categories, enabled) VALUES (1, 'My indexer', 'newznab', 'http://127.0.0.1:9/api', 'mrw1:i+JlsPDpulP/gFNXTMg93cTWXdLBV7CTC43w+6tKXrgYNoHpHG9t3eTrrqlrKjNZyoZltv4zSQkz4+1S.rdDtpmJL0yDAtUFxS5WHMiSpca/iiUEyDV2xP14NAjd+MjDVNPaVjCSmjT/hJwvaal8vWQ86ak0', '2000,5000', 0);
INSERT INTO download_clients (id, name, kind, config_enc, enabled) VALUES (1, 'qBittorrent', 'qbittorrent', 'mrw1:M7A9sRFtgXfpZBBHmHIPTYiv124PmJ7InVuSsieOpOhrXCZcLMEk9l1FAobboltQpKKUrHGbQgpHT+bG.YS+JaE6ZnKe+AILNegCRt2xLX5al0BPaEEcKO2yt1iyeeSr+y8gDUX3k/nmQ1DwTBroBijL2nAHqNwAyzWiE4DrQPcYhCV/9UwLnoYS24pS5voFqKjO/JE8Ts8wws9XoOUbd', 0);
INSERT INTO remote_path_mappings (id, download_client_id, client_path, local_path) VALUES (1, 1, '/downloads', '/data/downloads');
INSERT INTO queue_items (id, media_item_id, episode_ids, download_client_id, indexer_id, client_item_id, release_title, size_bytes, status, progress, added_at, updated_at) VALUES (1, 2, '[2]', 1, 1, 'abcdef', 'Breaking.Bad.S01E02.1080p.WEB-DL-GRP', 900000000, 'downloading', 0.4, 1766000400, 1766000500);
INSERT INTO blocklist (id, media_item_id, release_title, reason, created_at) VALUES (1, 2, 'Breaking.Bad.S01E02.CAM', 'failed', 1766000400);
INSERT INTO grab_history (id, media_item_id, episode_ids, indexer_id, download_client_id, event, release_title, size_bytes, details, created_at) VALUES (1, 1, '[]', 1, 1, 'imported', 'The.Matrix.1999.1080p.BluRay.x265-GRP', 4000000000, '{"file":"The Matrix (1999).mkv"}', 1766000000), (2, 2, '[2]', 1, 1, 'grabbed', 'Breaking.Bad.S01E02.1080p.WEB-DL-GRP', 900000000, '{}', 1766000400);
INSERT INTO trash (id, storage_backend_id, trash_key, original_key, media_item_id, title, size_bytes, reason, file_json, trashed_at, expires_at) VALUES (1, 1, '/media/films/.marrow-trash/old.mkv', '/media/films/The Matrix (1999)/old.mkv', 1, 'The Matrix', 2000000000, 'upgraded', '{"resolution":720}', 1766000000, 4102444800);

INSERT INTO sync_targets (id, name, kind, config_enc, enabled) VALUES (1, 'Jellyfin', 'jellyfin', 'mrw1:i+JlsPDpulP/gFNXTMg93cTWXdLBV7CTC43w+6tKXrgYNoHpHG9t3eTrrqlrKjNZyoZltv4zSQkz4+1S.rdDtpmJL0yDAtUFxS5WHMiSpca/iiUEyDV2xP14NAjd+MjDVNPaVjCSmjT/hJwvaal8vWQ86ak0', 0);
INSERT INTO notification_channels (id, name, kind, config_enc, events_json, enabled) VALUES (1, 'Phone', 'ntfy', 'mrw1:GzVp8lb8IyeqxohA7tuvqXu4lxVnb/zRTP2+q9bKTJPSYu1rtCA5/OTBs463hBbDANBkFvp1IwNhAgD5.65qtbs7GYEioBBJtiGRj3B/9HCDR4xotwRxoN4mfnY4ZRxS1PSfjseMk7h99NvtyPSHKFC+B', '["grab","failure"]', 0);
UPDATE tunnel_config SET mode = 'external', token_enc = 'mrw1:GzVp8lb8IyeqxohA7tuvqXu4lxVnb/zRTP2+q9bKTJPSYu1rtCA5/OTBs463hBbDANBkFvp1IwNhAgD5.65qtbs7GYEioBBJtiGRj3B/9HCDR4xotwRxoN4mfnY4ZRxS1PSfjseMk7h99NvtyPSHKFC+B', hostname = 'marrow.example.com', updated_at = 1766000000;
INSERT INTO backups (id, path, kind, size_bytes, schema_version, created_at) VALUES (1, '@DATA@/backups/marrow-20251217-193320-manual.zip', 'manual', 100, 3, 1766000000);
INSERT INTO metadata_cache (key, body, expires_at) VALUES ('/movie/603', x'7B7D', 4102444800);

INSERT INTO artists_stub (id, name) VALUES (1, 'Someone');
INSERT INTO albums_stub (id, artist_id, title) VALUES (1, 1, 'Something');
INSERT INTO tracks_stub (id, album_id, title) VALUES (1, 1, 'Somehow');
