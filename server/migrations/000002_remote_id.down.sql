-- NOT NULL не возвращаем: при уже пустых ключах такой down не проходит.
ALTER TABLE works DROP CONSTRAINT works_remote_id_format;
