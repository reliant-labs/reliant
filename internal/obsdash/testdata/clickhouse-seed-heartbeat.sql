-- Check-ins of the heartbeat default's cases, in env ENV (the test names a
-- fresh one per run, so earlier runs' rows never answer). Budgets are
-- every + grace as heartbeatInput declares them.
CREATE TABLE IF NOT EXISTS otel_logs (Timestamp DateTime64(9), ResourceAttributes Map(String,String), LogAttributes Map(String,String), Body String, ServiceName String DEFAULT '', SeverityText String DEFAULT '') ENGINE = MergeTree ORDER BY Timestamp;
INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body) VALUES
-- on-time (1h10m): ok 30m ago.
(now() - INTERVAL 30 MINUTE, map('deployment.environment.name','ENV'), map('checkin.name','on-time','checkin.status','ok'), 'forge.checkin'),
-- late (1h10m): ok 2h ago.
(now() - INTERVAL 120 MINUTE, map('deployment.environment.name','ENV'), map('checkin.name','late','checkin.status','ok'), 'forge.checkin'),
-- failed (24h10m): ok 3h ago, then an error 1h ago.
(now() - INTERVAL 180 MINUTE, map('deployment.environment.name','ENV'), map('checkin.name','failed','checkin.status','ok'), 'forge.checkin'),
(now() - INTERVAL 60 MINUTE, map('deployment.environment.name','ENV'), map('checkin.name','failed','checkin.status','error'), 'forge.checkin'),
-- recovered (24h10m): an error 2h ago, then ok 1h ago.
(now() - INTERVAL 120 MINUTE, map('deployment.environment.name','ENV'), map('checkin.name','recovered','checkin.status','error'), 'forge.checkin'),
(now() - INTERVAL 60 MINUTE, map('deployment.environment.name','ENV'), map('checkin.name','recovered','checkin.status','ok'), 'forge.checkin'),
-- elsewhere (1h10m): its only ok is another env's.
(now() - INTERVAL 10 MINUTE, map('deployment.environment.name','ENV-other'), map('checkin.name','elsewhere','checkin.status','ok'), 'forge.checkin'),
-- erroring (1h10m): errors only, so no ok within the budget: missed wins.
(now() - INTERVAL 30 MINUTE, map('deployment.environment.name','ENV'), map('checkin.name','erroring','checkin.status','error'), 'forge.checkin'),
-- sched-on-time (*/5, 10m grace: due 10-15m ago): ok 2m ago.
(now() - INTERVAL 2 MINUTE, map('deployment.environment.name','ENV'), map('checkin.name','sched-on-time','checkin.status','ok'), 'forge.checkin'),
-- sched-late (*/5, 10m grace): ok 20m ago, before the run due 10-15m ago.
(now() - INTERVAL 20 MINUTE, map('deployment.environment.name','ENV'), map('checkin.name','sched-late','checkin.status','ok'), 'forge.checkin'),
-- unrelated: a log record that is not a check-in.
(now() - INTERVAL 5 MINUTE, map('deployment.environment.name','ENV'), map('checkin.status','ok'), 'hello');
