WITH v AS (
  SELECT Props['utm_campaign'] AS campaign, multiIf(Props['utm_content'] = '', '', Props['utm_content'] IN ('01JITEM1', '01JITEM2') OR match(Props['utm_content'], '^step-[0-9]{1,2}$'), Props['utm_content'], '(other)') AS content, lower(Props['utm_source']) AS source, uniqExact(if(DayVisitor != '', (EnvId, DayVisitor, ''), (EnvId, toString(toDate(Timestamp, 'UTC')), VisitorId))) AS visitors
  FROM product_events
  WHERE Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)} AND (empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, EnvId)) AND EventName = 'page_viewed' AND Props['utm_campaign'] IN ('launch', 'spring-launch')
    AND DeviceType != 'bot' AND (DayVisitor != '' OR VisitorId != '')
  GROUP BY campaign, content, source
), s AS (
  SELECT Props['utm_campaign'] AS campaign, multiIf(Props['utm_content'] = '', '', Props['utm_content'] IN ('01JITEM1', '01JITEM2') OR match(Props['utm_content'], '^step-[0-9]{1,2}$'), Props['utm_content'], '(other)') AS content, lower(Props['utm_source']) AS source, uniqExactIf((EnvId, UserId), UserId != '') AS signups
  FROM product_events
  WHERE Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)} AND (empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, EnvId)) AND EventName IN ('user_signed_up') AND Props['utm_campaign'] IN ('launch', 'spring-launch')
  GROUP BY campaign, content, source
), g AS (
  SELECT campaign, content, source, sum(visitors) AS vd, sum(signups) AS su
  FROM (SELECT campaign, content, source, visitors, toUInt64(0) AS signups FROM v
        UNION ALL SELECT campaign, content, source, toUInt64(0) AS visitors, signups FROM s)
  GROUP BY campaign, content, source
)
SELECT kind, campaign, content, source, visitors, signups, visitors_hidden, signups_hidden, n_groups, hidden_groups FROM (
  SELECT 'group' AS kind, campaign, content, source,
         if(vd >= 3, vd, toUInt64(0)) AS visitors, if(su >= 3, su, toUInt64(0)) AS signups,
         toUInt64(vd > 0 AND vd < 3) AS visitors_hidden, toUInt64(su > 0 AND su < 3) AS signups_hidden,
         toUInt64(0) AS n_groups, toUInt64(0) AS hidden_groups
  FROM (SELECT campaign, content, source, vd, su FROM g WHERE vd >= 3 OR su >= 3
        ORDER BY vd DESC, su DESC, campaign, content, source LIMIT 50)
  UNION ALL
  SELECT 'summary' AS kind, '' AS campaign, '' AS content, '' AS source,
         toUInt64(0) AS visitors, toUInt64(0) AS signups, toUInt64(0) AS visitors_hidden, toUInt64(0) AS signups_hidden,
         countIf(vd >= 3 OR su >= 3) AS n_groups, countIf(NOT (vd >= 3 OR su >= 3)) AS hidden_groups
  FROM g
)
