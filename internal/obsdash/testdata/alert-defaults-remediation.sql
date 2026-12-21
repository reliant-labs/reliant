-- MlRemediationFailed (ml-remediation-failed) severity=warning for=0s interval=1m
SELECT LogAttributes['cluster_id'] AS cluster_id,
       LogAttributes['rule'] AS rule,
       LogAttributes['action'] AS action,
       LogAttributes['subject'] AS subject,
       count() AS value
FROM otel_logs
WHERE Timestamp >= now() - INTERVAL 30 MINUTE
  AND LogAttributes['event.name'] = 'ml.remediation.failed'
  AND LogAttributes['cluster_id'] IN ('cluster-a', 'cluster-b')
GROUP BY cluster_id, rule, action, subject
HAVING value >= 1
ORDER BY cluster_id, rule, action, subject

-- MlRemediationProposed (ml-remediation-proposed) severity=info for=0s interval=1m
SELECT LogAttributes['cluster_id'] AS cluster_id,
       LogAttributes['rule'] AS rule,
       LogAttributes['action'] AS action,
       LogAttributes['subject'] AS subject,
       count() AS value
FROM otel_logs
WHERE Timestamp >= now() - INTERVAL 15 MINUTE
  AND LogAttributes['event.name'] = 'ml.remediation.proposed'
  AND LogAttributes['cluster_id'] IN ('cluster-a', 'cluster-b')
GROUP BY cluster_id, rule, action, subject
HAVING value >= 1
ORDER BY cluster_id, rule, action, subject

-- MlRemediationStorm (ml-remediation-storm) severity=critical for=0s interval=1m
SELECT LogAttributes['cluster_id'] AS cluster_id,
       count() AS value
FROM otel_logs
WHERE Timestamp >= now() - INTERVAL 60 MINUTE
  AND LogAttributes['event.name'] = 'ml.remediation.suppressed'
  AND LogAttributes['cluster_id'] IN ('cluster-a', 'cluster-b')
  AND LogAttributes['reason'] = 'budget'
GROUP BY cluster_id
HAVING value >= 1
ORDER BY cluster_id

