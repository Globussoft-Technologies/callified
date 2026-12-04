CREATE TABLE IF NOT EXISTS user_session_versions (
    user_id BIGINT NOT NULL PRIMARY KEY,
    version BIGINT NOT NULL
) ENGINE=InnoDB;
