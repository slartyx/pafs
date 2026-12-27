-- Server settings the admin changed in the web UI (settings > server); they win over the PAFS_*
-- environment variables of the same name (key without the prefix). Only the settings that work
-- without a restart can be stored here (see internal/config/settings.go).
CREATE TABLE server_settings (
    key        text PRIMARY KEY,
    value      text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    updated_by text
);
