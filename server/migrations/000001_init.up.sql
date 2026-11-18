CREATE TABLE revision_seq (
    id integer PRIMARY KEY CHECK (id = 1),
    value bigint NOT NULL
);

INSERT INTO revision_seq (id, value) VALUES (1, 0);

CREATE TABLE works (
    id bigint PRIMARY KEY,
    remote_id text NOT NULL UNIQUE,
    title text,
    author text,
    publisher text,
    description text,
    series text,
    last_read bigint,
    deleted smallint NOT NULL DEFAULT 0 CHECK (deleted IN (0, 1)),
    revision bigint NOT NULL
);

CREATE SEQUENCE works_id_seq AS bigint OWNED BY works.id;

CREATE INDEX works_revision_idx ON works (revision);

CREATE TABLE editions (
    id bigint PRIMARY KEY,
    work_id bigint NOT NULL REFERENCES works (id),
    format text NOT NULL CHECK (format IN (
        'CHM', 'DOC', 'DOCX', 'DJVU', 'EPUB', 'FB2', 'FB2ZIP', 'FB3',
        'HTML', 'MOBI', 'PDB', 'PDF', 'PRC', 'RTF', 'TXT'
    )),
    remote_key text NOT NULL UNIQUE CHECK (position('/' IN remote_key) = 0),
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
    content_hash text NOT NULL CHECK (content_hash ~ '^[0-9a-f]{64}$'),
    object_key text NOT NULL CHECK (object_key ~ '^[0-9a-f]{2}/[0-9a-f]{64}$'),
    UNIQUE (work_id, format)
);

CREATE SEQUENCE editions_id_seq AS bigint OWNED BY editions.id;

CREATE INDEX editions_content_hash_idx ON editions (content_hash);

CREATE TABLE work_genres (
    work_id bigint NOT NULL REFERENCES works (id),
    "position" integer NOT NULL,
    name text NOT NULL,
    PRIMARY KEY (work_id, "position")
);
