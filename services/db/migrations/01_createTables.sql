-- migrate:up

CREATE TABLE links (
    id UUID PRIMARY KEY,
    short_url TEXT UNIQUE NOT NULL,
    target_url TEXT NOT NULL
)


-- migrate:down

DROP TABLE IF EXISTS links;
