-- 仅在旧服务商数据库运行。停止旧生图提交与结算后、切换服务商前执行。
-- 将进行中的异步冻结记入服务商自己的账本，原表和金额均保留。
UPDATE oa_credit_entry AS e
JOIN official_image_job AS j
  ON j.tenant_id=e.tenant_id AND BINARY j.appid=BINARY e.appid AND j.credit_id=e.id
JOIN official_image_job_attempt AS a ON a.active_job_id=j.id
SET e.stages=JSON_SET(e.stages,'$[0].async_image',1)
WHERE e.state='running' AND JSON_TYPE(JSON_EXTRACT(e.stages,'$[0]'))='OBJECT'
  AND COALESCE(JSON_EXTRACT(e.stages,'$[0].async_image'),0)<>1;
