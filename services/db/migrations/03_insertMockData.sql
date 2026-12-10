-- migrate:up

INSERT INTO links (short_url, target_url) 
VALUES 
    ('test1', 'https://akamai.com'),
    ('test2', 'https://example.com'),
    ('cyberwave', 'https://cyberwave.agh.edu.pl');


-- migrate:down

TRUNCATE TABLE links RESTART IDENTITY CASCADE;