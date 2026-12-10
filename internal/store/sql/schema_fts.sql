-- 仅运行时执行（不被 sqlc 读取）。
-- 语句之间必须保留一个空行，程序按空行切分后逐条 Exec。

CREATE VIRTUAL TABLE IF NOT EXISTS msg_fts USING fts5(
    content_text,
    content='chat_message',
    content_rowid='id',
    tokenize='trigram'
);

CREATE TRIGGER IF NOT EXISTS msg_fts_ai AFTER INSERT ON chat_message BEGIN
    INSERT INTO msg_fts(rowid, content_text) VALUES (new.id, new.content_text);
END;

CREATE TRIGGER IF NOT EXISTS msg_fts_ad AFTER DELETE ON chat_message BEGIN
    INSERT INTO msg_fts(msg_fts, rowid, content_text) VALUES ('delete', old.id, old.content_text);
END;

CREATE TRIGGER IF NOT EXISTS msg_fts_au AFTER UPDATE ON chat_message BEGIN
    INSERT INTO msg_fts(msg_fts, rowid, content_text) VALUES ('delete', old.id, old.content_text);
    INSERT INTO msg_fts(rowid, content_text) VALUES (new.id, new.content_text);
END;
