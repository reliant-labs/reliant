SELECT toString(back) AS period, if(n > 0 AND n < 3, toInt64(-1), toInt64(n)) AS users
FROM (
  SELECT intDiv(toUnixTimestamp64Nano({to:DateTime64(9)}) - 1 - toUnixTimestamp64Nano(Timestamp), 2592000000000000) AS back, uniqExact(UserId) AS n
  FROM product_events
  WHERE Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)} AND (empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, EnvId)) AND UserId != '' AND UserId NOT IN (SELECT UserId FROM product_events WHERE (empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, EnvId)) AND EventName = 'internal_user') AND EventName NOT IN ('billing_subscription_state', 'hosted_footprint', 'subscription_started', 'subscription_changed', 'subscription_canceled', 'subscription_past_due', 'topup_purchased', 'coupon_redeemed', 'claimable_account_created', 'internal_user')
  GROUP BY back
)
