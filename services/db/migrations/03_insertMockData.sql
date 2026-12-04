-- migrate:up

INSERT INTO links (id, short_url, target_url) 
VALUES 
    (gen_random_uuid(), 'test1', 'https://akamai.com'),
    (gen_random_uuid(), 'test2', 'https://example.com'),
    (gen_random_uuid(), 'cyberwave', 'https://cyberwave.agh.edu.pl');


-- migrate:down

TRUNCATE TABLE links RESTART IDENTITY;