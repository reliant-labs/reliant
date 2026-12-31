-- totals
SELECT ServiceName AS service,
       countIf(SpanAttributes['lcp'] != '') AS lcp_samples,
       if(lcp_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['lcp']), SpanAttributes['lcp'] != '')) AS lcp_p75,
       countIf(SpanAttributes['inp'] != '') AS inp_samples,
       if(inp_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['inp']), SpanAttributes['inp'] != '')) AS inp_p75,
       countIf(SpanAttributes['cls'] != '') AS cls_samples,
       if(cls_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['cls']), SpanAttributes['cls'] != '')) AS cls_p75,
       countIf(SpanAttributes['fcp'] != '') AS fcp_samples,
       if(fcp_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['fcp']), SpanAttributes['fcp'] != '')) AS fcp_p75,
       countIf(SpanAttributes['ttfb'] != '') AS ttfb_samples,
       if(ttfb_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['ttfb']), SpanAttributes['ttfb'] != '')) AS ttfb_p75
FROM otel_traces
WHERE Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
    AND (empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, ResourceAttributes['reliant.env.id']))
    AND (ResourceAttributes['reliant.env.id'] != '' OR empty({envs:Array(String)}) OR has({envs:Array(String)}, ResourceAttributes['deployment.environment.name']))
    AND (empty({services:Array(String)}) OR has({services:Array(String)}, ServiceName))
    AND SpanName = 'webvitals'
    AND ResourceAttributes['rum.sessionId'] != ''
GROUP BY service ORDER BY count() DESC, service LIMIT 201
-- route
SELECT ServiceName AS service, if(path(SpanAttributes['location.href']) = '', '(unknown)', path(SpanAttributes['location.href'])) AS key,
       countIf(SpanAttributes['lcp'] != '') AS lcp_samples,
       if(lcp_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['lcp']), SpanAttributes['lcp'] != '')) AS lcp_p75,
       countIf(SpanAttributes['inp'] != '') AS inp_samples,
       if(inp_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['inp']), SpanAttributes['inp'] != '')) AS inp_p75,
       countIf(SpanAttributes['cls'] != '') AS cls_samples,
       if(cls_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['cls']), SpanAttributes['cls'] != '')) AS cls_p75,
       countIf(SpanAttributes['fcp'] != '') AS fcp_samples,
       if(fcp_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['fcp']), SpanAttributes['fcp'] != '')) AS fcp_p75,
       countIf(SpanAttributes['ttfb'] != '') AS ttfb_samples,
       if(ttfb_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['ttfb']), SpanAttributes['ttfb'] != '')) AS ttfb_p75
FROM otel_traces
WHERE Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
    AND (empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, ResourceAttributes['reliant.env.id']))
    AND (ResourceAttributes['reliant.env.id'] != '' OR empty({envs:Array(String)}) OR has({envs:Array(String)}, ResourceAttributes['deployment.environment.name']))
    AND (empty({services:Array(String)}) OR has({services:Array(String)}, ServiceName))
    AND SpanName = 'webvitals'
    AND ResourceAttributes['rum.sessionId'] != ''
GROUP BY service, key ORDER BY count() DESC, service, key LIMIT 21
-- release
SELECT ServiceName AS service, if(ResourceAttributes['service.version'] = '', '(unknown)', ResourceAttributes['service.version']) AS key,
       countIf(SpanAttributes['lcp'] != '') AS lcp_samples,
       if(lcp_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['lcp']), SpanAttributes['lcp'] != '')) AS lcp_p75,
       countIf(SpanAttributes['inp'] != '') AS inp_samples,
       if(inp_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['inp']), SpanAttributes['inp'] != '')) AS inp_p75,
       countIf(SpanAttributes['cls'] != '') AS cls_samples,
       if(cls_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['cls']), SpanAttributes['cls'] != '')) AS cls_p75,
       countIf(SpanAttributes['fcp'] != '') AS fcp_samples,
       if(fcp_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['fcp']), SpanAttributes['fcp'] != '')) AS fcp_p75,
       countIf(SpanAttributes['ttfb'] != '') AS ttfb_samples,
       if(ttfb_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['ttfb']), SpanAttributes['ttfb'] != '')) AS ttfb_p75
FROM otel_traces
WHERE Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
    AND (empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, ResourceAttributes['reliant.env.id']))
    AND (ResourceAttributes['reliant.env.id'] != '' OR empty({envs:Array(String)}) OR has({envs:Array(String)}, ResourceAttributes['deployment.environment.name']))
    AND (empty({services:Array(String)}) OR has({services:Array(String)}, ServiceName))
    AND SpanName = 'webvitals'
    AND ResourceAttributes['rum.sessionId'] != ''
GROUP BY service, key ORDER BY max(Timestamp) DESC, service, key LIMIT 21
