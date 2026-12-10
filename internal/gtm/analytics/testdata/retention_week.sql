SELECT toString(back) AS period, if(a > 0 AND a < 3, toInt64(-1), toInt64(a)) AS users, if(r > 0 AND r < 3, toInt64(-1), toInt64(r)) AS retained, if(c > 0 AND c < 3, toInt64(-1), toInt64(c)) AS churned, if(w > 0 AND w < 3, toInt64(-1), toInt64(w)) AS new_users
FROM (
  SELECT back, countIf(has(ps, back)) AS a, countIf(has(ps, back) AND has(ps, back + 1)) AS r,
    countIf(has(ps, back + 1) AND NOT has(ps, back)) AS c, countIf(has(ps, back) AND NOT has(ps, back + 1)) AS w
  FROM (
    SELECT groupUniqArray(intDiv(toUnixTimestamp64Nano({to:DateTime64(9)}) - 1 - toUnixTimestamp64Nano(Timestamp), 604800000000000)) AS ps
    FROM product_events
    WHERE Timestamp >= {from:DateTime64(9)} - toIntervalSecond(604800) AND Timestamp < {to:DateTime64(9)} AND (empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, EnvId)) AND UserId != '' AND UserId NOT IN (SELECT UserId FROM product_events WHERE (empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, EnvId)) AND EventName = 'internal_user') AND EventName NOT IN ('billing_subscription_state', 'hosted_footprint', 'subscription_started', 'subscription_changed', 'subscription_canceled', 'subscription_past_due', 'topup_purchased', 'coupon_redeemed', 'claimable_account_created', 'internal_user')
    GROUP BY UserId
  )
  ARRAY JOIN range(4) AS back
  GROUP BY back
)
