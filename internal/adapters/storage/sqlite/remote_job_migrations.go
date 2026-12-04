package sqlite

// 保留已发布的核验表迁移，以兼容旧数据库和已有记录。
const remoteJobSchema = `
CREATE TABLE remote_jobs(
 seq INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, owner TEXT NOT NULL, request_key TEXT NOT NULL, digest TEXT NOT NULL,
 spec TEXT NOT NULL CHECK(json_valid(spec)), state TEXT NOT NULL, updated INTEGER NOT NULL,
 UNIQUE(owner,request_key));
CREATE INDEX remote_jobs_ready ON remote_jobs(state,seq);
CREATE INDEX remote_jobs_owner ON remote_jobs(owner,seq);
PRAGMA user_version=11;`

const jobBatchSchema = `
CREATE TABLE remote_batches(id TEXT PRIMARY KEY,owner TEXT NOT NULL,request_key TEXT NOT NULL,digest TEXT NOT NULL,stop_on_failure INTEGER NOT NULL,UNIQUE(owner,request_key));
ALTER TABLE remote_jobs ADD COLUMN batch_id TEXT REFERENCES remote_batches(id);
CREATE INDEX remote_jobs_batch ON remote_jobs(batch_id,seq);
CREATE TABLE remote_job_deps(job TEXT NOT NULL REFERENCES remote_jobs(id),requires TEXT NOT NULL REFERENCES remote_jobs(id),PRIMARY KEY(job,requires));
PRAGMA user_version=12;`

const jobEventSchema = `
CREATE TABLE remote_job_events(
 seq INTEGER PRIMARY KEY,job_id TEXT NOT NULL UNIQUE REFERENCES remote_jobs(id),owner TEXT NOT NULL,
 state TEXT NOT NULL,created INTEGER NOT NULL,acknowledged INTEGER);
CREATE INDEX remote_job_event_inbox ON remote_job_events(owner,seq) WHERE acknowledged IS NULL;
INSERT INTO remote_job_events(job_id,owner,state,created) SELECT id,owner,state,updated FROM remote_jobs
 WHERE state NOT IN ('queued','running','cancelling') ORDER BY seq;
CREATE TRIGGER remote_job_finished AFTER UPDATE OF state ON remote_jobs
 WHEN OLD.state!=NEW.state AND NEW.state NOT IN ('queued','running','cancelling')
 BEGIN INSERT INTO remote_job_events(job_id,owner,state,created) VALUES(NEW.id,NEW.owner,NEW.state,unixepoch()); END;
PRAGMA user_version=13;`

const jobPolicySchema = `
CREATE TABLE remote_job_policy(id INTEGER PRIMARY KEY CHECK(id=1),parallel INTEGER NOT NULL CHECK(parallel BETWEEN 1 AND 8),
 quota INTEGER NOT NULL CHECK(quota BETWEEN 1 AND 512),revision INTEGER NOT NULL CHECK(revision>0));
INSERT INTO remote_job_policy VALUES(1,3,64,1);
PRAGMA user_version=14;`

const jobHistorySchema = `
CREATE TABLE remote_job_history(seq INTEGER PRIMARY KEY,job TEXT NOT NULL REFERENCES remote_jobs(id),at INTEGER NOT NULL,state TEXT NOT NULL,snapshot INTEGER NOT NULL DEFAULT 0);
CREATE INDEX remote_job_history_cursor ON remote_job_history(job,seq);
INSERT INTO remote_job_history(job,at,state,snapshot) SELECT id,updated,state,1 FROM remote_jobs ORDER BY seq;
CREATE TRIGGER job_created AFTER INSERT ON remote_jobs BEGIN INSERT INTO remote_job_history(job,at,state) VALUES(NEW.id,NEW.updated,NEW.state); END;
CREATE TRIGGER job_transition AFTER UPDATE OF state ON remote_jobs WHEN OLD.state!=NEW.state
 BEGIN INSERT INTO remote_job_history(job,at,state) VALUES(NEW.id,unixepoch(),NEW.state); END;
PRAGMA user_version=15;`

const remoteBuildSchema = `CREATE TABLE remote_build_jobs(
	id TEXT PRIMARY KEY, owner TEXT NOT NULL, workspace TEXT NOT NULL REFERENCES remote_workspaces(id) ON DELETE CASCADE,
	request_key TEXT NOT NULL, identity TEXT NOT NULL, profile TEXT NOT NULL, dispatch TEXT NOT NULL, created INTEGER NOT NULL,
	UNIQUE(owner,workspace,request_key));
	CREATE INDEX remote_build_owner ON remote_build_jobs(owner,workspace,identity,created);
	PRAGMA user_version=16;`
