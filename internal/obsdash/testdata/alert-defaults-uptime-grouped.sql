-- CertificateExpiring (certificate-expiring) severity=warning for=10m interval=5m
-- summary: {{ if $labels.grouped_by }}The certificate {{ $labels.host }} serves expires in {{ $value }} days{{ else }}The certificate {{ $labels.check }} serves expires in {{ $value }} days{{ end }}
WITH series AS (
    SELECT Attributes['check'] AS check,
           arraySort(x -> x.2, groupArray((MetricName, TimeUnix, Value, Attributes['http.response.status_code'], Attributes['error.type']))) AS pts
    FROM otel_metrics_gauge
    WHERE MetricName IN ('uptime.check.up', 'uptime.check.duration', 'tls.cert.expiry_seconds')
      AND TimeUnix >= now() - INTERVAL 30 MINUTE
      AND ResourceAttributes['deployment.environment.name'] = 'prod'
      AND Attributes['check'] IN ('route-a', 'route-b', 'route-billing-x', 'route-billing-y', 'route-c', 'route-d', 'route-e', 'route-web-a', 'route-web-b', 'status')
    GROUP BY check
), judged AS (
    SELECT check,
           arrayFilter(p -> p.1 = 'uptime.check.up', pts) AS ups,
           arrayFilter(p -> p.1 = 'uptime.check.duration', pts) AS durs,
           arrayFilter(p -> p.1 = 'tls.cert.expiry_seconds', pts) AS certs
    FROM series
), expiring AS (
    SELECT check, ups, durs, certs,
           length(ups) AS n,
           round(certs[length(certs)].3 / 86400, 1) AS days,
           transform(check, ['route-a', 'route-b', 'route-billing-x', 'route-billing-y', 'route-c', 'route-d', 'route-e', 'route-web-a', 'route-web-b'], ['api.example.com', 'api.example.com', 'billing.example.com', 'billing.example.com', 'api.example.com', 'api.example.com', 'api.example.com', 'web.example.com', 'web.example.com'], '') AS cert_host
    FROM judged
    WHERE length(certs) > 0
)
SELECT check, '' AS host, '' AS grouped_by,
       days AS value,
       toJSONString(CAST(tuple(
           'certificate_expiring', 'tls_expiry', concat('certificate_expiring/', check, '/-'),
           days, 'days',
           'days until the certificate the last probe saw expires',
           tuple(toFloat64(14), toFloat64(3)),
           '30m',
           tuple(arrayConcat(
                   if(n > 0 AND (ups[n].4 != '' OR ups[n].5 != ''), [tuple('last_status', check, toFloat64OrZero(ups[n].4), toFloat64(0), if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)))], []),
                   if(length(durs) > 0, [tuple('latency_seconds', check, durs[length(durs)].3, toFloat64(0), concat('the last probe took ', toString(round(durs[length(durs)].3, 3)), 's'))], []),
                   if(length(certs) > 0, [tuple('tls_expiry_days', check, round(certs[length(certs)].3 / 86400, 1), toFloat64(14), concat('the certificate expires in ', toString(round(certs[length(certs)].3 / 86400, 1)), ' days'))], []))),
           ['forge obs metrics query prod uptime.check.up --group-by check --since 3h', 'forge obs metrics query prod uptime.check.duration --group-by check --since 3h']
       ), 'Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(warn_days Float64, critical_days Float64), window String, context Tuple(findings Array(Tuple(code String, ref String, value Float64, `limit` Float64, message String))), next Array(String))')) AS why
FROM expiring
WHERE cert_host = '' AND days <= 14 AND days > 3
UNION ALL
SELECT transform(cert_host, ['api.example.com', 'billing.example.com', 'web.example.com'], ['route-a', 'route-billing-x', 'route-web-a'], '') AS check, cert_host AS host, 'host' AS grouped_by,
       min(days) AS value,
       toJSONString(CAST(tuple(
           'certificate_expiring', 'tls_expiry', concat('certificate_expiring/host:', cert_host, '/-'),
           min(days), 'days',
           'days until the certificate the host serves expires, the soonest any of its checks saw',
           tuple(toFloat64(14), toFloat64(3)),
           '30m',
           tuple([tuple('tls_expiry_days', cert_host, min(days), toFloat64(14),
                        concat('the certificate ', cert_host, ' serves expires in ', toString(min(days)), ' days (seen by ', toString(count()), ' checks)'))]),
           ['forge obs metrics query prod uptime.check.up --group-by check --since 3h', 'forge obs metrics query prod uptime.check.duration --group-by check --since 3h']
       ), 'Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(warn_days Float64, critical_days Float64), window String, context Tuple(findings Array(Tuple(code String, ref String, value Float64, `limit` Float64, message String))), next Array(String))')) AS why
FROM expiring
WHERE cert_host != ''
GROUP BY cert_host
HAVING min(days) <= 14 AND min(days) > 3

-- CertificateExpiringSoon (certificate-expiring) severity=critical for=10m interval=5m
-- summary: {{ if $labels.grouped_by }}The certificate {{ $labels.host }} serves expires in {{ $value }} days{{ else }}The certificate {{ $labels.check }} serves expires in {{ $value }} days{{ end }}
WITH series AS (
    SELECT Attributes['check'] AS check,
           arraySort(x -> x.2, groupArray((MetricName, TimeUnix, Value, Attributes['http.response.status_code'], Attributes['error.type']))) AS pts
    FROM otel_metrics_gauge
    WHERE MetricName IN ('uptime.check.up', 'uptime.check.duration', 'tls.cert.expiry_seconds')
      AND TimeUnix >= now() - INTERVAL 30 MINUTE
      AND ResourceAttributes['deployment.environment.name'] = 'prod'
      AND Attributes['check'] IN ('route-a', 'route-b', 'route-billing-x', 'route-billing-y', 'route-c', 'route-d', 'route-e', 'route-web-a', 'route-web-b', 'status')
    GROUP BY check
), judged AS (
    SELECT check,
           arrayFilter(p -> p.1 = 'uptime.check.up', pts) AS ups,
           arrayFilter(p -> p.1 = 'uptime.check.duration', pts) AS durs,
           arrayFilter(p -> p.1 = 'tls.cert.expiry_seconds', pts) AS certs
    FROM series
), expiring AS (
    SELECT check, ups, durs, certs,
           length(ups) AS n,
           round(certs[length(certs)].3 / 86400, 1) AS days,
           transform(check, ['route-a', 'route-b', 'route-billing-x', 'route-billing-y', 'route-c', 'route-d', 'route-e', 'route-web-a', 'route-web-b'], ['api.example.com', 'api.example.com', 'billing.example.com', 'billing.example.com', 'api.example.com', 'api.example.com', 'api.example.com', 'web.example.com', 'web.example.com'], '') AS cert_host
    FROM judged
    WHERE length(certs) > 0
)
SELECT check, '' AS host, '' AS grouped_by,
       days AS value,
       toJSONString(CAST(tuple(
           'certificate_expiring', 'tls_expiry', concat('certificate_expiring/', check, '/-'),
           days, 'days',
           'days until the certificate the last probe saw expires',
           tuple(toFloat64(14), toFloat64(3)),
           '30m',
           tuple(arrayConcat(
                   if(n > 0 AND (ups[n].4 != '' OR ups[n].5 != ''), [tuple('last_status', check, toFloat64OrZero(ups[n].4), toFloat64(0), if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)))], []),
                   if(length(durs) > 0, [tuple('latency_seconds', check, durs[length(durs)].3, toFloat64(0), concat('the last probe took ', toString(round(durs[length(durs)].3, 3)), 's'))], []),
                   if(length(certs) > 0, [tuple('tls_expiry_days', check, round(certs[length(certs)].3 / 86400, 1), toFloat64(14), concat('the certificate expires in ', toString(round(certs[length(certs)].3 / 86400, 1)), ' days'))], []))),
           ['forge obs metrics query prod uptime.check.up --group-by check --since 3h', 'forge obs metrics query prod uptime.check.duration --group-by check --since 3h']
       ), 'Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(warn_days Float64, critical_days Float64), window String, context Tuple(findings Array(Tuple(code String, ref String, value Float64, `limit` Float64, message String))), next Array(String))')) AS why
FROM expiring
WHERE cert_host = '' AND days <= 3
UNION ALL
SELECT transform(cert_host, ['api.example.com', 'billing.example.com', 'web.example.com'], ['route-a', 'route-billing-x', 'route-web-a'], '') AS check, cert_host AS host, 'host' AS grouped_by,
       min(days) AS value,
       toJSONString(CAST(tuple(
           'certificate_expiring', 'tls_expiry', concat('certificate_expiring/host:', cert_host, '/-'),
           min(days), 'days',
           'days until the certificate the host serves expires, the soonest any of its checks saw',
           tuple(toFloat64(14), toFloat64(3)),
           '30m',
           tuple([tuple('tls_expiry_days', cert_host, min(days), toFloat64(14),
                        concat('the certificate ', cert_host, ' serves expires in ', toString(min(days)), ' days (seen by ', toString(count()), ' checks)'))]),
           ['forge obs metrics query prod uptime.check.up --group-by check --since 3h', 'forge obs metrics query prod uptime.check.duration --group-by check --since 3h']
       ), 'Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(warn_days Float64, critical_days Float64), window String, context Tuple(findings Array(Tuple(code String, ref String, value Float64, `limit` Float64, message String))), next Array(String))')) AS why
FROM expiring
WHERE cert_host != ''
GROUP BY cert_host
HAVING min(days) <= 3

-- UptimeCheckDown (uptime-check-failing) severity=critical for=0s interval=1m
-- summary: {{ if $labels.grouped_by }}The route checks of {{ $labels.backend }} are failing, the longest for {{ $value }} probes in a row; the alert's findings name each failing check{{ else }}{{ $labels.check }} has failed {{ $value }} probes in a row{{ end }}
WITH series AS (
    SELECT Attributes['check'] AS check,
           arraySort(x -> x.2, groupArray((MetricName, TimeUnix, Value, Attributes['http.response.status_code'], Attributes['error.type']))) AS pts
    FROM otel_metrics_gauge
    WHERE MetricName IN ('uptime.check.up', 'uptime.check.duration', 'tls.cert.expiry_seconds')
      AND TimeUnix >= now() - INTERVAL 30 MINUTE
      AND ResourceAttributes['deployment.environment.name'] = 'prod'
      AND Attributes['check'] IN ('route-a', 'route-b', 'route-billing-x', 'route-billing-y', 'route-c', 'route-d', 'route-e', 'route-web-a', 'route-web-b', 'status')
    GROUP BY check
), judged AS (
    SELECT check,
           arrayFilter(p -> p.1 = 'uptime.check.up', pts) AS ups,
           arrayFilter(p -> p.1 = 'uptime.check.duration', pts) AS durs,
           arrayFilter(p -> p.1 = 'tls.cert.expiry_seconds', pts) AS certs
    FROM series
), counted AS (
    SELECT check, ups, durs, certs,
           length(ups) AS n,
           arrayLastIndex(p -> p.3 > 0, ups) AS last_up,
           n - last_up AS failures,
           transform(check, ['route-a', 'route-b', 'route-billing-x', 'route-billing-y', 'route-c', 'route-d', 'route-e', 'route-web-a', 'route-web-b'], ['app/api:8080', 'app/api:8080', 'app/billing:8443', 'app/billing:8443', 'app/api:8080', 'app/api:8080', 'app/api:8080', 'app/web:80', 'app/web:80'], '') AS backend,
           n > 0 AND failures > 0 AND ups[n].2 >= now() - INTERVAL 15 MINUTE AS failing,
           ups[last_up + 1].2 AS run_start
    FROM judged
), spanned AS (
    SELECT *,
           minIf(run_start, failing) OVER (PARTITION BY backend) AS b_start,
           countIf(failing) OVER (PARTITION BY backend) AS b_failing
    FROM counted
), joined AS (
    SELECT *,
           backend != '' AND b_failing > 0 AND arrayExists(p -> p.3 = 0 AND p.2 >= b_start, ups) AS member
    FROM spanned
), keyed AS (
    SELECT *,
           check AS member_check,
           member AND countIf(member) OVER (PARTITION BY backend) >= 2 AS grouped
    FROM joined
)
SELECT check, backend, '' AS grouped_by,
       failures AS value,
       toJSONString(CAST(tuple(
           'uptime_check', 'consecutive_failures', concat('uptime_check/', check, '/-'),
           toFloat64(failures), 'probes',
           'probes since the last passing one, read from the up gauge',
           tuple(toFloat64(3), toFloat64(10)),
           '30m',
           formatDateTime(ups[last_up + 1].2, '%Y-%m-%dT%H:%i:%SZ', 'UTC'),
           tuple(arrayConcat(
                   if(n > 0 AND (ups[n].4 != '' OR ups[n].5 != ''), [tuple('last_status', check, toFloat64OrZero(ups[n].4), toFloat64(0), if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)))], []),
                   if(length(durs) > 0, [tuple('latency_seconds', check, durs[length(durs)].3, toFloat64(0), concat('the last probe took ', toString(round(durs[length(durs)].3, 3)), 's'))], []),
                   if(length(certs) > 0, [tuple('tls_expiry_days', check, round(certs[length(certs)].3 / 86400, 1), toFloat64(0), concat('the certificate expires in ', toString(round(certs[length(certs)].3 / 86400, 1)), ' days'))], []))),
           ['forge obs metrics query prod uptime.check.up --group-by check --since 3h', 'forge obs metrics query prod uptime.check.duration --group-by check --since 3h']
       ), 'Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(failures Float64, critical_failures Float64), window String, since String, context Tuple(findings Array(Tuple(code String, ref String, value Float64, `limit` Float64, message String))), next Array(String))')) AS why
FROM keyed
WHERE NOT grouped AND n > 0 AND failures >= 10
  AND ups[n].2 >= now() - INTERVAL 15 MINUTE
UNION ALL
SELECT transform(backend, ['app/api:8080', 'app/billing:8443', 'app/web:80'], ['route-a', 'route-billing-x', 'route-web-a'], '') AS check, backend, 'backend' AS grouped_by,
       maxIf(failures, failing) AS value,
       toJSONString(CAST(tuple(
           'uptime_check', 'consecutive_failures', concat('uptime_check/backend:', backend, '/-'),
           toFloat64(maxIf(failures, failing)), 'probes',
           'the longest run of failed probes among the failing checks of the backend, read from the up gauge',
           tuple(toFloat64(3), toFloat64(10)),
           '30m',
           formatDateTime(min(b_start), '%Y-%m-%dT%H:%i:%SZ', 'UTC'),
           tuple(arrayConcat(
               [tuple('failing_checks', backend, toFloat64(countIf(failing)), toFloat64(2),
                      concat(toString(countIf(failing)), ' checks of ', backend, ' are failing'))],
               arraySlice(arraySort(f -> f.2, groupArrayIf(tuple('last_status', member_check, toFloat64OrZero(ups[n].4), toFloat64(0),
                   concat(if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)),
                          ', ', toString(failures), ' failed probes in a row')), failing)), 1, 25))),
           ['forge obs metrics query prod uptime.check.up --group-by check --since 3h', 'forge obs metrics query prod uptime.check.duration --group-by check --since 3h']
       ), 'Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(failures Float64, critical_failures Float64), window String, since String, context Tuple(findings Array(Tuple(code String, ref String, value Float64, `limit` Float64, message String))), next Array(String))')) AS why
FROM keyed
WHERE grouped
GROUP BY backend
HAVING countIf(failing) > 0 AND maxIf(failures, failing) >= 10

-- UptimeCheckFailing (uptime-check-failing) severity=warning for=0s interval=1m
-- summary: {{ if $labels.grouped_by }}The route checks of {{ $labels.backend }} are failing, the longest for {{ $value }} probes in a row; the alert's findings name each failing check{{ else }}{{ $labels.check }} has failed {{ $value }} probes in a row{{ end }}
WITH series AS (
    SELECT Attributes['check'] AS check,
           arraySort(x -> x.2, groupArray((MetricName, TimeUnix, Value, Attributes['http.response.status_code'], Attributes['error.type']))) AS pts
    FROM otel_metrics_gauge
    WHERE MetricName IN ('uptime.check.up', 'uptime.check.duration', 'tls.cert.expiry_seconds')
      AND TimeUnix >= now() - INTERVAL 30 MINUTE
      AND ResourceAttributes['deployment.environment.name'] = 'prod'
      AND Attributes['check'] IN ('route-a', 'route-b', 'route-billing-x', 'route-billing-y', 'route-c', 'route-d', 'route-e', 'route-web-a', 'route-web-b', 'status')
    GROUP BY check
), judged AS (
    SELECT check,
           arrayFilter(p -> p.1 = 'uptime.check.up', pts) AS ups,
           arrayFilter(p -> p.1 = 'uptime.check.duration', pts) AS durs,
           arrayFilter(p -> p.1 = 'tls.cert.expiry_seconds', pts) AS certs
    FROM series
), counted AS (
    SELECT check, ups, durs, certs,
           length(ups) AS n,
           arrayLastIndex(p -> p.3 > 0, ups) AS last_up,
           n - last_up AS failures,
           transform(check, ['route-a', 'route-b', 'route-billing-x', 'route-billing-y', 'route-c', 'route-d', 'route-e', 'route-web-a', 'route-web-b'], ['app/api:8080', 'app/api:8080', 'app/billing:8443', 'app/billing:8443', 'app/api:8080', 'app/api:8080', 'app/api:8080', 'app/web:80', 'app/web:80'], '') AS backend,
           n > 0 AND failures > 0 AND ups[n].2 >= now() - INTERVAL 15 MINUTE AS failing,
           ups[last_up + 1].2 AS run_start
    FROM judged
), spanned AS (
    SELECT *,
           minIf(run_start, failing) OVER (PARTITION BY backend) AS b_start,
           countIf(failing) OVER (PARTITION BY backend) AS b_failing
    FROM counted
), joined AS (
    SELECT *,
           backend != '' AND b_failing > 0 AND arrayExists(p -> p.3 = 0 AND p.2 >= b_start, ups) AS member
    FROM spanned
), keyed AS (
    SELECT *,
           check AS member_check,
           member AND countIf(member) OVER (PARTITION BY backend) >= 2 AS grouped
    FROM joined
)
SELECT check, backend, '' AS grouped_by,
       failures AS value,
       toJSONString(CAST(tuple(
           'uptime_check', 'consecutive_failures', concat('uptime_check/', check, '/-'),
           toFloat64(failures), 'probes',
           'probes since the last passing one, read from the up gauge',
           tuple(toFloat64(3), toFloat64(10)),
           '30m',
           formatDateTime(ups[last_up + 1].2, '%Y-%m-%dT%H:%i:%SZ', 'UTC'),
           tuple(arrayConcat(
                   if(n > 0 AND (ups[n].4 != '' OR ups[n].5 != ''), [tuple('last_status', check, toFloat64OrZero(ups[n].4), toFloat64(0), if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)))], []),
                   if(length(durs) > 0, [tuple('latency_seconds', check, durs[length(durs)].3, toFloat64(0), concat('the last probe took ', toString(round(durs[length(durs)].3, 3)), 's'))], []),
                   if(length(certs) > 0, [tuple('tls_expiry_days', check, round(certs[length(certs)].3 / 86400, 1), toFloat64(0), concat('the certificate expires in ', toString(round(certs[length(certs)].3 / 86400, 1)), ' days'))], []))),
           ['forge obs metrics query prod uptime.check.up --group-by check --since 3h', 'forge obs metrics query prod uptime.check.duration --group-by check --since 3h']
       ), 'Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(failures Float64, critical_failures Float64), window String, since String, context Tuple(findings Array(Tuple(code String, ref String, value Float64, `limit` Float64, message String))), next Array(String))')) AS why
FROM keyed
WHERE NOT grouped AND n > 0 AND failures >= 3 AND failures < 10
  AND ups[n].2 >= now() - INTERVAL 15 MINUTE
UNION ALL
SELECT transform(backend, ['app/api:8080', 'app/billing:8443', 'app/web:80'], ['route-a', 'route-billing-x', 'route-web-a'], '') AS check, backend, 'backend' AS grouped_by,
       maxIf(failures, failing) AS value,
       toJSONString(CAST(tuple(
           'uptime_check', 'consecutive_failures', concat('uptime_check/backend:', backend, '/-'),
           toFloat64(maxIf(failures, failing)), 'probes',
           'the longest run of failed probes among the failing checks of the backend, read from the up gauge',
           tuple(toFloat64(3), toFloat64(10)),
           '30m',
           formatDateTime(min(b_start), '%Y-%m-%dT%H:%i:%SZ', 'UTC'),
           tuple(arrayConcat(
               [tuple('failing_checks', backend, toFloat64(countIf(failing)), toFloat64(2),
                      concat(toString(countIf(failing)), ' checks of ', backend, ' are failing'))],
               arraySlice(arraySort(f -> f.2, groupArrayIf(tuple('last_status', member_check, toFloat64OrZero(ups[n].4), toFloat64(0),
                   concat(if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)),
                          ', ', toString(failures), ' failed probes in a row')), failing)), 1, 25))),
           ['forge obs metrics query prod uptime.check.up --group-by check --since 3h', 'forge obs metrics query prod uptime.check.duration --group-by check --since 3h']
       ), 'Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(failures Float64, critical_failures Float64), window String, since String, context Tuple(findings Array(Tuple(code String, ref String, value Float64, `limit` Float64, message String))), next Array(String))')) AS why
FROM keyed
WHERE grouped
GROUP BY backend
HAVING countIf(failing) > 0 AND maxIf(failures, failing) >= 3 AND maxIf(failures, failing) < 10

