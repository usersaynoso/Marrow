-- Added by schemas 5 to 7 (Marrow v0.1.7).
INSERT INTO watched (id, user_id, media_item_id, episode_id, watched, watched_at, source, updated_at) VALUES (1, 1, 1, NULL, 1, 1766000600, 'marrow', 1766000600), (2, 2, 2, 1, 0, 1766000700, 'trakt', 1766000800);
INSERT INTO play_positions (id, user_id, media_item_id, episode_id, media_file_id, position_seconds, duration_seconds, updated_at) VALUES (1, 1, 2, 1, 2, 1234.5, 3480, 1766000900);
INSERT INTO trakt_links (user_id, account_id, username, client_id, tokens_enc, linked_at, direction) VALUES (1, 'admin-1', 'admin', 'an-app', 'mrw1:GzVp8lb8IyeqxohA7tuvqXu4lxVnb/zRTP2+q9bKTJPSYu1rtCA5/OTBs463hBbDANBkFvp1IwNhAgD5.65qtbs7GYEioBBJtiGRj3B/9HCDR4xotwRxoN4mfnY4ZRxS1PSfjseMk7h99NvtyPSHKFC+B', 1766000000, 'from');
INSERT INTO trakt_marks (user_id, media_item_id, episode_id, seen_at) VALUES (1, 1, NULL, 1766000600);
INSERT INTO trakt_shows (user_id, media_item_id, trakt_id) VALUES (1, 2, 1388);
INSERT INTO settings (key, value) VALUES ('app.last_version', '"v0.1.7"');
-- 0.1.7 let an admin set a Trakt app of their own. The first link above was
-- made with one, this one with Marrow's.
INSERT INTO trakt_links (user_id, account_id, username, client_id, tokens_enc, linked_at, started) VALUES (2, 'child-1', 'child', 'marrows-own-app', 'mrw1:GzVp8lb8IyeqxohA7tuvqXu4lxVnb/zRTP2+q9bKTJPSYu1rtCA5/OTBs463hBbDANBkFvp1IwNhAgD5.65qtbs7GYEioBBJtiGRj3B/9HCDR4xotwRxoN4mfnY4ZRxS1PSfjseMk7h99NvtyPSHKFC+B', 1766000000, 1);
INSERT INTO settings (key, value) VALUES ('trakt', '{"off":false,"client_id":"an-app","client_secret_enc":"mrw1:DMTV9hAWWhknBVziyDNZi8GB1kp/TjZUceVSKhaPIyDuFxiBlvbF5CWO56J02sn3z0zF9gg/rgBf9zVN.zFALBcAZWoWlUl/Rxk6lYphrN5bMlTsJFq2EeJDaiEImSosPUhh0yGzN","redirect_uri":"urn:ietf:wg:oauth:2.0:oob"}');
