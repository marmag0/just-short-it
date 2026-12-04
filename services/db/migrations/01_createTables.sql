-- migrate:up

CREATE TABLE links (
    id UUID PRIMARY KEY,
    short_url TEXT,
    target_url TEXT
)


-- migrate:down

DROP TABLE IF EXISTS links;
