CREATE TABLE IF NOT EXISTS otel_logs (Timestamp DateTime64(9), ResourceAttributes Map(String,String), LogAttributes Map(String,String), Body String, ServiceName String DEFAULT '', SeverityText String DEFAULT '') ENGINE = MergeTree ORDER BY Timestamp;
TRUNCATE TABLE otel_logs;

-- Kubernetes events of cron jobs, as the node agent writes them: a CronJob's own events carry the CronJob's name
-- (the cron's workload name), a run's Job events the Job's ("<cronjob>-<scheduled minutes since the epoch>").
-- The crons: nightly (named nightly-dev in this env), prune, report, fresh, zoned.

-- RUNS (Job objects)
-- nightly-dev: an older run completed, the newest hit its backoff limit: fires.
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 3 HOUR, map('reliant.env.id','env-1','k8s.workload.name','nightly-dev-29000001','k8s.object.kind','Job'), map('k8s.event.reason','Completed','k8s.event.type','Normal'), 'Job completed';
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 1 HOUR, map('reliant.env.id','env-1','k8s.workload.name','nightly-dev-29000002','k8s.object.kind','Job'), map('k8s.event.reason','BackoffLimitExceeded','k8s.event.type','Warning'), 'Job has reached the specified backoff limit';
-- prune: failed, then a later run completed: cleared.
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 5 HOUR, map('reliant.env.id','env-1','k8s.workload.name','prune-29000003','k8s.object.kind','Job'), map('k8s.event.reason','DeadlineExceeded','k8s.event.type','Warning'), '';
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 1 HOUR, map('reliant.env.id','env-1','k8s.workload.name','prune-29000004','k8s.object.kind','Job'), map('k8s.event.reason','Completed','k8s.event.type','Normal'), '';
-- report: its only run ran past its deadline: fires. A Pod event named like the Job must not count.
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 2 HOUR, map('reliant.env.id','env-1','k8s.workload.name','report-29000005','k8s.object.kind','Job'), map('k8s.event.reason','DeadlineExceeded','k8s.event.type','Warning'), '';
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 1 HOUR, map('reliant.env.id','env-1','k8s.workload.name','report-29000006','k8s.object.kind','Pod'), map('k8s.event.reason','BackoffLimitExceeded','k8s.event.type','Warning'), '';
-- zoned: a failure older than the 24h window: silent.
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 30 HOUR, map('reliant.env.id','env-1','k8s.workload.name','zoned-29000007','k8s.object.kind','Job'), map('k8s.event.reason','BackoffLimitExceeded','k8s.event.type','Warning'), '';
-- fresh: a standalone Job named from a hex spec hash, and another project's cron run: neither is one of our crons' runs.
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 1 HOUR, map('reliant.env.id','env-1','k8s.workload.name','fresh-abcdef1234','k8s.object.kind','Job'), map('k8s.event.reason','BackoffLimitExceeded','k8s.event.type','Warning'), '';
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 1 HOUR, map('reliant.env.id','env-1','k8s.workload.name','other-29000008','k8s.object.kind','Job'), map('k8s.event.reason','BackoffLimitExceeded','k8s.event.type','Warning'), '';
-- env-2: prune's newest run failed there, and only there.
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 1 HOUR, map('reliant.env.id','env-2','k8s.workload.name','prune-29000009','k8s.object.kind','Job'), map('k8s.event.reason','BackoffLimitExceeded','k8s.event.type','Warning'), '';

-- SCHEDULING (CronJob objects)
-- nightly-dev: started a run, then missed one past its starting deadline: fires.
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 3 HOUR, map('reliant.env.id','env-1','k8s.workload.name','nightly-dev','k8s.object.kind','CronJob'), map('k8s.event.reason','SuccessfulCreate','k8s.event.type','Normal'), 'Created job nightly-dev-29000001';
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 2 HOUR, map('reliant.env.id','env-1','k8s.workload.name','nightly-dev','k8s.object.kind','CronJob'), map('k8s.event.reason','MissSchedule','k8s.event.type','Warning'), 'Missed scheduled time to start a job';
-- prune: missed one, then started the next: cleared.
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 3 HOUR, map('reliant.env.id','env-1','k8s.workload.name','prune','k8s.object.kind','CronJob'), map('k8s.event.reason','MissSchedule','k8s.event.type','Warning'), '';
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 1 HOUR, map('reliant.env.id','env-1','k8s.workload.name','prune','k8s.object.kind','CronJob'), map('k8s.event.reason','SuccessfulCreate','k8s.event.type','Normal'), '';
-- report: could not create a run's Job (a quota, say): fires.
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 20 MINUTE, map('reliant.env.id','env-1','k8s.workload.name','report','k8s.object.kind','CronJob'), map('k8s.event.reason','FailedCreate','k8s.event.type','Warning'), '';
-- zoned: names a time zone the cluster does not know: fires.
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 10 MINUTE, map('reliant.env.id','env-1','k8s.workload.name','zoned','k8s.object.kind','CronJob'), map('k8s.event.reason','UnknownTimeZone','k8s.event.type','Warning'), '';
-- fresh: missed a run; the SuccessfulCreate after it is a Job's (it created a pod), not the CronJob's: still fires.
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 30 MINUTE, map('reliant.env.id','env-1','k8s.workload.name','fresh','k8s.object.kind','CronJob'), map('k8s.event.reason','TooManyMissedTimes','k8s.event.type','Warning'), '';
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 10 MINUTE, map('reliant.env.id','env-1','k8s.workload.name','fresh-29000010','k8s.object.kind','Job'), map('k8s.event.reason','SuccessfulCreate','k8s.event.type','Normal'), '';
-- another project's CronJob, and a Deployment's FailedCreate-like event: neither is one of our crons.
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 10 MINUTE, map('reliant.env.id','env-1','k8s.workload.name','other','k8s.object.kind','CronJob'), map('k8s.event.reason','MissSchedule','k8s.event.type','Warning'), '';
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 10 MINUTE, map('reliant.env.id','env-1','k8s.workload.name','prune','k8s.object.kind','ReplicaSet'), map('k8s.event.reason','FailedCreate','k8s.event.type','Warning'), '';
-- env-2: report missed a run there, and only there.
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) SELECT now() - INTERVAL 10 MINUTE, map('reliant.env.id','env-2','k8s.workload.name','report','k8s.object.kind','CronJob'), map('k8s.event.reason','MissSchedule','k8s.event.type','Warning'), '';
