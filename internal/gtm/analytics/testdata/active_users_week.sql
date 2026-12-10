SELECT toString(back) AS period, if(n > 0 AND n < 3, toInt64(-1), toInt64(n)) AS users
FROM (
  SELECT intDiv(toUnixTimestamp64Nano({to:DateTime64(9)}) - 1 - toUnixTimestamp64Nano(Timestamp), 604800000000000) AS back, uniqExact(UserId) AS n
  FROM product_events
  WHERE Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)} AND (empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, EnvId)) AND UserId != '' AND UserId NOT IN (SELECT UserId FROM product_events WHERE (empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, EnvId)) AND EventName = 'internal_user') AND EventName IN ('chat.started', 'project_created')
  GROUP BY back
)
