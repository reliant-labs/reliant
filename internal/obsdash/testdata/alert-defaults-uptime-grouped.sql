-- CertificateExpiring (certificate-expiring) severity=warning for=10m interval=5m
-- summary: The certificate {{ or $labels.host $labels.check }} serves expires in {{ $value }} days
WITH probes AS (
    SELECT Attributes['check'] AS name,
           indexOf(['route-a', 'route-b', 'route-billing-x', 'route-billing-y', 'route-c', 'route-d', 'route-e', 'route-web-a', 'route-web-b', 'status'], name) AS k,
           (MetricName, TimeUnix, Value, Attributes['http.response.status_code'], Attributes['error.type'], Attributes['uptime.maintenance']) AS sample
    FROM otel_metrics_gauge
    WHERE MetricName IN ('uptime.check.up', 'uptime.check.duration', 'tls.cert.expiry_seconds')
      AND TimeUnix >= now() - INTERVAL 30 MINUTE
      AND ResourceAttributes['deployment.environment.name'] = 'prod'
      AND k > 0
), series AS (
    SELECT name,
           any(['', 'api.example.com', 'billing.example.com', 'web.example.com'][[2, 2, 3, 3, 2, 2, 2, 4, 4, 1][k]]) AS subject,
           arraySort(x -> x.2, groupArray(sample)) AS pts
    FROM probes
    GROUP BY name
), judged AS (
    SELECT name, subject,
           arrayFilter(p -> p.1 = 'uptime.check.up', pts) AS probed,
           arraySlice(probed, arrayLastIndex(p -> p.6 = 'true', probed) + 1) AS ups,
           arrayFilter(p -> p.1 = 'uptime.check.duration', pts) AS durs,
           arrayFilter(p -> p.1 = 'tls.cert.expiry_seconds', pts) AS certs,
           length(ups) AS n
    FROM series
), expiring AS (
    SELECT *,
           if(subject = '', name, '') AS alone,
           round(certs[length(certs)].3 / 86400, 1) AS days,
           arrayConcat(
                   if(n > 0 AND (ups[n].4 != '' OR ups[n].5 != ''), [tuple('last_status', name, toFloat64OrZero(ups[n].4), toFloat64(0), if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)))], []),
                   if(length(durs) > 0, [tuple('latency_seconds', name, durs[length(durs)].3, toFloat64(0), concat('the last probe took ', toString(round(durs[length(durs)].3, 3)), 's'))], []),
                   if(length(certs) > 0, [tuple('tls_expiry_days', name, round(certs[length(certs)].3 / 86400, 1), toFloat64(14), concat('the certificate expires in ', toString(round(certs[length(certs)].3 / 86400, 1)), ' days'))], [])) AS findings
    FROM judged
    WHERE length(certs) > 0
)
SELECT alone AS check,
       subject AS host,
       if(host = '', '', 'host') AS grouped_by,
       min(days) AS value,
       toJSONString(CAST(tuple(
           'certificate_expiring', 'tls_expiry', concat('certificate_expiring/', if(host = '', check, concat('host:', host)), '/-'),
           value, 'days',
           'days until the certificate the last probe saw expires',
           tuple(toFloat64(14), toFloat64(3)),
           '30m',
           tuple(argMin(findings, (days, name))),
           ['forge obs metrics query prod uptime.check.up --group-by check --since 3h', 'forge obs metrics query prod uptime.check.duration --group-by check --since 3h']
       ), 'Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(warn_days Float64, critical_days Float64), window String, context Tuple(findings Array(Tuple(code String, ref String, value Float64, `limit` Float64, message String))), next Array(String))')) AS why
FROM expiring
GROUP BY subject, alone
HAVING value <= 14 AND value > 3
ORDER BY host, check

-- CertificateExpiringSoon (certificate-expiring) severity=critical for=10m interval=5m
-- summary: The certificate {{ or $labels.host $labels.check }} serves expires in {{ $value }} days
WITH probes AS (
    SELECT Attributes['check'] AS name,
           indexOf(['route-a', 'route-b', 'route-billing-x', 'route-billing-y', 'route-c', 'route-d', 'route-e', 'route-web-a', 'route-web-b', 'status'], name) AS k,
           (MetricName, TimeUnix, Value, Attributes['http.response.status_code'], Attributes['error.type'], Attributes['uptime.maintenance']) AS sample
    FROM otel_metrics_gauge
    WHERE MetricName IN ('uptime.check.up', 'uptime.check.duration', 'tls.cert.expiry_seconds')
      AND TimeUnix >= now() - INTERVAL 30 MINUTE
      AND ResourceAttributes['deployment.environment.name'] = 'prod'
      AND k > 0
), series AS (
    SELECT name,
           any(['', 'api.example.com', 'billing.example.com', 'web.example.com'][[2, 2, 3, 3, 2, 2, 2, 4, 4, 1][k]]) AS subject,
           arraySort(x -> x.2, groupArray(sample)) AS pts
    FROM probes
    GROUP BY name
), judged AS (
    SELECT name, subject,
           arrayFilter(p -> p.1 = 'uptime.check.up', pts) AS probed,
           arraySlice(probed, arrayLastIndex(p -> p.6 = 'true', probed) + 1) AS ups,
           arrayFilter(p -> p.1 = 'uptime.check.duration', pts) AS durs,
           arrayFilter(p -> p.1 = 'tls.cert.expiry_seconds', pts) AS certs,
           length(ups) AS n
    FROM series
), expiring AS (
    SELECT *,
           if(subject = '', name, '') AS alone,
           round(certs[length(certs)].3 / 86400, 1) AS days,
           arrayConcat(
                   if(n > 0 AND (ups[n].4 != '' OR ups[n].5 != ''), [tuple('last_status', name, toFloat64OrZero(ups[n].4), toFloat64(0), if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)))], []),
                   if(length(durs) > 0, [tuple('latency_seconds', name, durs[length(durs)].3, toFloat64(0), concat('the last probe took ', toString(round(durs[length(durs)].3, 3)), 's'))], []),
                   if(length(certs) > 0, [tuple('tls_expiry_days', name, round(certs[length(certs)].3 / 86400, 1), toFloat64(14), concat('the certificate expires in ', toString(round(certs[length(certs)].3 / 86400, 1)), ' days'))], [])) AS findings
    FROM judged
    WHERE length(certs) > 0
)
SELECT alone AS check,
       subject AS host,
       if(host = '', '', 'host') AS grouped_by,
       min(days) AS value,
       toJSONString(CAST(tuple(
           'certificate_expiring', 'tls_expiry', concat('certificate_expiring/', if(host = '', check, concat('host:', host)), '/-'),
           value, 'days',
           'days until the certificate the last probe saw expires',
           tuple(toFloat64(14), toFloat64(3)),
           '30m',
           tuple(argMin(findings, (days, name))),
           ['forge obs metrics query prod uptime.check.up --group-by check --since 3h', 'forge obs metrics query prod uptime.check.duration --group-by check --since 3h']
       ), 'Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(warn_days Float64, critical_days Float64), window String, context Tuple(findings Array(Tuple(code String, ref String, value Float64, `limit` Float64, message String))), next Array(String))')) AS why
FROM expiring
GROUP BY subject, alone
HAVING value <= 3
ORDER BY host, check

-- UptimeCheckDown (uptime-check-failing) severity=critical for=0s interval=1m
-- summary: {{ if $labels.backend }}Route checks of {{ $labels.backend }} are failing, the longest for {{ $value }} probes in a row{{ else }}{{ $labels.check }} has failed {{ $value }} probes in a row{{ end }}
WITH probes AS (
    SELECT Attributes['check'] AS name,
           indexOf(['route-a', 'route-b', 'route-billing-x', 'route-billing-y', 'route-c', 'route-d', 'route-e', 'route-web-a', 'route-web-b', 'status'], name) AS k,
           (MetricName, TimeUnix, Value, Attributes['http.response.status_code'], Attributes['error.type'], Attributes['uptime.maintenance']) AS sample
    FROM otel_metrics_gauge
    WHERE MetricName IN ('uptime.check.up', 'uptime.check.duration', 'tls.cert.expiry_seconds')
      AND TimeUnix >= now() - INTERVAL 30 MINUTE
      AND ResourceAttributes['deployment.environment.name'] = 'prod'
      AND k > 0
), series AS (
    SELECT name,
           any(['', 'app/api:8080', 'app/billing:8443', 'app/web:80'][[2, 2, 3, 3, 2, 2, 2, 4, 4, 1][k]]) AS subject,
           arraySort(x -> x.2, groupArray(sample)) AS pts
    FROM probes
    GROUP BY name
), judged AS (
    SELECT name, subject,
           arrayFilter(p -> p.1 = 'uptime.check.up', pts) AS probed,
           arraySlice(probed, arrayLastIndex(p -> p.6 = 'true', probed) + 1) AS ups,
           arrayFilter(p -> p.1 = 'uptime.check.duration', pts) AS durs,
           arrayFilter(p -> p.1 = 'tls.cert.expiry_seconds', pts) AS certs,
           length(ups) AS n
    FROM series
), counted AS (
    SELECT *,
           if(subject = '', name, '') AS alone,
           arrayLastIndex(p -> p.3 > 0, ups) AS last_up,
           n - last_up AS failures,
           n > 0 AND ups[n].2 >= now() - INTERVAL 15 MINUTE AS fresh,
           fresh AND failures > 0 AS failing,
           arrayMap(i -> (ups[i].2,
                          arrayFirstIndex((p, k) -> k > i AND p.3 > 0, ups, arrayEnumerate(ups)) AS up_again,
                          if(up_again = 0, now(), ups[up_again].2),
                          toInt64(if(up_again = 0, n + 1, up_again)) - i),
                    arrayFilter(i -> ups[i].3 = 0 AND (i = 1 OR ups[i - 1].3 > 0), arrayEnumerate(ups))) AS runs
    FROM judged
), outage AS (
    SELECT *,
           arrayFold((b, r) -> if(r.3 >= b, least(b, r.1), b),
                     arrayReverseSort(r -> r.3, groupArrayArrayIf(runs, fresh) OVER (PARTITION BY subject, alone)),
                     minIf(ups[last_up + 1].2, failing) OVER (PARTITION BY subject, alone)) AS began
    FROM counted
), found AS (
    SELECT *,
           arrayCount(p -> p.3 = 0 AND p.2 >= began, ups) AS failed_since,
           arrayCount(p -> p.3 > 0 AND p.2 >= began, ups) AS passed_since,
           arrayMax(arrayPushBack(arrayMap(r -> if(r.3 >= began, r.4, 0), runs), 0)) AS longest,
           if(subject = '', arrayConcat(
                   if(n > 0 AND (ups[n].4 != '' OR ups[n].5 != ''), [tuple('last_status', name, toFloat64OrZero(ups[n].4), toFloat64(0), if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)))], []),
                   if(length(durs) > 0, [tuple('latency_seconds', name, durs[length(durs)].3, toFloat64(0), concat('the last probe took ', toString(round(durs[length(durs)].3, 3)), 's'))], []),
                   if(length(certs) > 0, [tuple('tls_expiry_days', name, round(certs[length(certs)].3 / 86400, 1), toFloat64(0), concat('the certificate expires in ', toString(round(certs[length(certs)].3 / 86400, 1)), ' days'))], [])), [tuple('last_status', name, toFloat64OrZero(ups[n].4), toFloat64(0),
                   concat(if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)),
                          ', ', toString(failures), ' failed probes in a row'))]) AS findings
    FROM outage
)
SELECT alone AS check,
       subject AS backend,
       if(backend = '', '', 'backend') AS grouped_by,
       multiIf(backend = '', '', countIf(fresh AND failed_since > 0 AND (failed_since >= passed_since OR failed_since >= 3)) * 2 > countIf(fresh), 'backend', 'route') AS scope,
       maxIf(longest, fresh) AS value,
       toJSONString(CAST(tuple(
           'uptime_check', 'consecutive_failures',
           if(backend = '', '', concat(
               if(length(worst) = 1,
                  concat(worst[1].2, ' has failed ', toString(worst[1].1), ' probes in a row (1 of ', toString(countIf(fresh)), ' route checks of ', backend, ')'),
                  concat(toString(length(worst)), ' of ', toString(countIf(fresh)), ' route checks of ', backend, ' are failing, the longest for ', toString(worst[1].1), ' probes in a row: ',
                         arrayStringConcat(arrayMap(w -> w.2, arraySlice(worst, 1, 3)), ', '),
                         if(length(worst) > 3, concat(' and ', toString(length(worst) - 3), ' more'), ''))))),
           concat('uptime_check/', if(backend = '', check, concat('backend:', backend)), '/-'),
           toFloat64(value), 'probes',
           'the longest run of failed probes in the outage, read from the up gauge',
           tuple(toFloat64(3), toFloat64(10)),
           '30m',
           formatDateTime(min(began), '%Y-%m-%dT%H:%i:%SZ', 'UTC'),
           tuple(arrayFlatten(arrayMap(w -> w.3, arraySlice(worst, 1, 25)))),
           ['forge obs metrics query prod uptime.check.up --group-by check --since 3h', 'forge obs metrics query prod uptime.check.duration --group-by check --since 3h']
       ), 'Tuple(detector String, signal String, summary String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(failures Float64, critical_failures Float64), window String, since String, context Tuple(findings Array(Tuple(code String, ref String, value Float64, `limit` Float64, message String))), next Array(String))')) AS why
FROM (
    SELECT *,
           arraySort(w -> (-w.1, w.2), groupArrayIf((failures, name, findings), failing) OVER (PARTITION BY subject, alone)) AS worst
    FROM found
)
GROUP BY subject, alone, worst
HAVING countIf(failing) > 0 AND value >= 10
ORDER BY backend, check

-- UptimeCheckFailing (uptime-check-failing) severity=warning for=0s interval=1m
-- summary: {{ if $labels.backend }}Route checks of {{ $labels.backend }} are failing, the longest for {{ $value }} probes in a row{{ else }}{{ $labels.check }} has failed {{ $value }} probes in a row{{ end }}
WITH probes AS (
    SELECT Attributes['check'] AS name,
           indexOf(['route-a', 'route-b', 'route-billing-x', 'route-billing-y', 'route-c', 'route-d', 'route-e', 'route-web-a', 'route-web-b', 'status'], name) AS k,
           (MetricName, TimeUnix, Value, Attributes['http.response.status_code'], Attributes['error.type'], Attributes['uptime.maintenance']) AS sample
    FROM otel_metrics_gauge
    WHERE MetricName IN ('uptime.check.up', 'uptime.check.duration', 'tls.cert.expiry_seconds')
      AND TimeUnix >= now() - INTERVAL 30 MINUTE
      AND ResourceAttributes['deployment.environment.name'] = 'prod'
      AND k > 0
), series AS (
    SELECT name,
           any(['', 'app/api:8080', 'app/billing:8443', 'app/web:80'][[2, 2, 3, 3, 2, 2, 2, 4, 4, 1][k]]) AS subject,
           arraySort(x -> x.2, groupArray(sample)) AS pts
    FROM probes
    GROUP BY name
), judged AS (
    SELECT name, subject,
           arrayFilter(p -> p.1 = 'uptime.check.up', pts) AS probed,
           arraySlice(probed, arrayLastIndex(p -> p.6 = 'true', probed) + 1) AS ups,
           arrayFilter(p -> p.1 = 'uptime.check.duration', pts) AS durs,
           arrayFilter(p -> p.1 = 'tls.cert.expiry_seconds', pts) AS certs,
           length(ups) AS n
    FROM series
), counted AS (
    SELECT *,
           if(subject = '', name, '') AS alone,
           arrayLastIndex(p -> p.3 > 0, ups) AS last_up,
           n - last_up AS failures,
           n > 0 AND ups[n].2 >= now() - INTERVAL 15 MINUTE AS fresh,
           fresh AND failures > 0 AS failing,
           arrayMap(i -> (ups[i].2,
                          arrayFirstIndex((p, k) -> k > i AND p.3 > 0, ups, arrayEnumerate(ups)) AS up_again,
                          if(up_again = 0, now(), ups[up_again].2),
                          toInt64(if(up_again = 0, n + 1, up_again)) - i),
                    arrayFilter(i -> ups[i].3 = 0 AND (i = 1 OR ups[i - 1].3 > 0), arrayEnumerate(ups))) AS runs
    FROM judged
), outage AS (
    SELECT *,
           arrayFold((b, r) -> if(r.3 >= b, least(b, r.1), b),
                     arrayReverseSort(r -> r.3, groupArrayArrayIf(runs, fresh) OVER (PARTITION BY subject, alone)),
                     minIf(ups[last_up + 1].2, failing) OVER (PARTITION BY subject, alone)) AS began
    FROM counted
), found AS (
    SELECT *,
           arrayCount(p -> p.3 = 0 AND p.2 >= began, ups) AS failed_since,
           arrayCount(p -> p.3 > 0 AND p.2 >= began, ups) AS passed_since,
           arrayMax(arrayPushBack(arrayMap(r -> if(r.3 >= began, r.4, 0), runs), 0)) AS longest,
           if(subject = '', arrayConcat(
                   if(n > 0 AND (ups[n].4 != '' OR ups[n].5 != ''), [tuple('last_status', name, toFloat64OrZero(ups[n].4), toFloat64(0), if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)))], []),
                   if(length(durs) > 0, [tuple('latency_seconds', name, durs[length(durs)].3, toFloat64(0), concat('the last probe took ', toString(round(durs[length(durs)].3, 3)), 's'))], []),
                   if(length(certs) > 0, [tuple('tls_expiry_days', name, round(certs[length(certs)].3 / 86400, 1), toFloat64(0), concat('the certificate expires in ', toString(round(certs[length(certs)].3 / 86400, 1)), ' days'))], [])), [tuple('last_status', name, toFloat64OrZero(ups[n].4), toFloat64(0),
                   concat(if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)),
                          ', ', toString(failures), ' failed probes in a row'))]) AS findings
    FROM outage
)
SELECT alone AS check,
       subject AS backend,
       if(backend = '', '', 'backend') AS grouped_by,
       maxIf(longest, fresh) AS value,
       toJSONString(CAST(tuple(
           'uptime_check', 'consecutive_failures',
           if(backend = '', '', concat(
               if(length(worst) = 1,
                  concat(worst[1].2, ' has failed ', toString(worst[1].1), ' probes in a row (1 of ', toString(countIf(fresh)), ' route checks of ', backend, ')'),
                  concat(toString(length(worst)), ' of ', toString(countIf(fresh)), ' route checks of ', backend, ' are failing, the longest for ', toString(worst[1].1), ' probes in a row: ',
                         arrayStringConcat(arrayMap(w -> w.2, arraySlice(worst, 1, 3)), ', '),
                         if(length(worst) > 3, concat(' and ', toString(length(worst) - 3), ' more'), ''))))),
           concat('uptime_check/', if(backend = '', check, concat('backend:', backend)), '/-'),
           toFloat64(value), 'probes',
           'the longest run of failed probes in the outage, read from the up gauge',
           tuple(toFloat64(3), toFloat64(10)),
           '30m',
           formatDateTime(min(began), '%Y-%m-%dT%H:%i:%SZ', 'UTC'),
           tuple(arrayFlatten(arrayMap(w -> w.3, arraySlice(worst, 1, 25)))),
           ['forge obs metrics query prod uptime.check.up --group-by check --since 3h', 'forge obs metrics query prod uptime.check.duration --group-by check --since 3h']
       ), 'Tuple(detector String, signal String, summary String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(failures Float64, critical_failures Float64), window String, since String, context Tuple(findings Array(Tuple(code String, ref String, value Float64, `limit` Float64, message String))), next Array(String))')) AS why
FROM (
    SELECT *,
           arraySort(w -> (-w.1, w.2), groupArrayIf((failures, name, findings), failing) OVER (PARTITION BY subject, alone)) AS worst
    FROM found
)
GROUP BY subject, alone, worst
HAVING countIf(failing) > 0 AND value >= 3 AND value < 10
ORDER BY backend, check

