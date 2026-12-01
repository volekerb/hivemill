-- Historical lessons schema captured at b36b0718; native reads must preserve it.

CREATE TABLE IF NOT EXISTS lessons (
  id TEXT PRIMARY KEY, title TEXT NOT NULL, roles TEXT NOT NULL,   -- comma list, each in ROLES or "all"
  what TEXT, rule TEXT NOT NULL, sources TEXT NOT NULL DEFAULT '',   -- comma list
  status TEXT NOT NULL DEFAULT 'open',                 -- open | applied | verified
  recurrences INTEGER NOT NULL DEFAULT 0,
  author TEXT, created TEXT NOT NULL, updated TEXT NOT NULL,
  applied_at TEXT, verified_at TEXT, verified_by TEXT, evidence TEXT);
CREATE TABLE IF NOT EXISTS lesson_links (
  id INTEGER PRIMARY KEY AUTOINCREMENT, lesson_id TEXT NOT NULL REFERENCES lessons(id),
  task_id TEXT, pr_url TEXT, via TEXT, merged_at TEXT, author TEXT, created TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS idx_lesson_links ON lesson_links(lesson_id);

INSERT INTO lessons(id,title,roles,what,rule,sources,status,recurrences,author,created,updated,applied_at,verified_at,verified_by,evidence)
VALUES ('L-001','Keep failures visible','coder,qa','Observed retries','Preserve failure evidence','T-0001,M7','verified',2,'lead','2026-10-01','2026-11-01','2026-10-02','2026-11-01','owner','Observed one successful recovery'),
('L-002','Read before retry','all',NULL,'Read the existing result','','open',0,NULL,'2026-11-02','2026-11-02',NULL,NULL,NULL,NULL);
INSERT INTO lesson_links(lesson_id,task_id,pr_url,via,merged_at,author,created) VALUES
('L-001','T-0001','https://github.com/example/project/pull/1','cli','2026-10-02','lead','2026-10-01');
INSERT INTO events(ts,actor,entity,entity_id,action,detail) VALUES
('2026-10-01','lead','lesson','L-001','add','Keep failures visible'),
('2026-11-01','owner','lesson','L-001','verified','Observed one successful recovery'),
('2026-11-02','owner','task','T-0001','other','not lesson history');
