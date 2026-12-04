-- migrate:up

ALTER TABLE links 
ADD CONSTRAINT valid_short_url 
check (
    short_url <> '' AND 
    length(short_url) >= 3 AND 
    length(short_url) <= 32 AND 
    short_url ~ '^[a-zA-Z0-9]+$'
);

ALTER TABLE links 
ADD CONSTRAINT valid_target_url 
check (
    target_url <> '' AND
    target_url ~ '^https?://.+'
);

-- migrate:down

ALTER TABLE links DROP CONSTRAINT valid_target_url;
ALTER TABLE links DROP CONSTRAINT valid_short_url;
