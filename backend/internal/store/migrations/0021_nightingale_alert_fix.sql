-- 修复夜莺告警的「已恢复仍显示触发」问题，并校正历史数据。
--
-- 背景：夜莺 v6/v7 的 is_recovered(bool) 才是恢复标志，status(int) 只是事件状态位。
-- 旧解析把 status 当 firing/resolved 字符串，int 0 落到默认分支被当成 firing，
-- 于是夜莺侧已经恢复的告警在平台里一直挂着。同时旧解析把 tags 字符串数组整段丢弃，
-- labels 缺维度，导致指纹失去区分度。

-- 1) 历史已收到恢复事件（is_recovered=true）却仍为 firing 的记录，就地置为 resolved。
--    这批数据是明确的脏数据，不依赖后续推送即可修正。
UPDATE alert_sources
SET status = 'resolved',
    ends_at = COALESCE(ends_at, updated_at),
    updated_at = now()
WHERE source = 'nightingale'
  AND status = 'firing'
  AND lower(COALESCE(raw->>'is_recovered', '')) IN ('true', '1');

-- 2) 补齐历史记录丢失的维度标签（tags 是 ["k=v", ...] 数组）。
--    只补不删，保留已有的 cluster / group_name 等上下文标签。
UPDATE alert_sources a
SET labels = a.labels || COALESCE((
        SELECT jsonb_object_agg(split_part(t, '=', 1), substr(t, strpos(t, '=') + 1))
        FROM jsonb_array_elements_text(
                 CASE WHEN jsonb_typeof(a.raw->'tags') = 'array' THEN a.raw->'tags' ELSE '[]'::jsonb END
             ) AS t
        WHERE strpos(t, '=') > 1
    ), '{}'::jsonb)
WHERE a.source = 'nightingale'
  AND jsonb_typeof(a.raw->'tags') = 'array';

-- 3) 指纹改用夜莺事件的 hash（规则 + 维度算出的官方去重键），
--    让后续推送的恢复事件能命中这些历史行，而不是各留一条僵尸。
--
--    同一个 hash 在历史数据里可能有多行（旧解析丢了维度标签，去重失效时产生的重复记录）。
--    UPDATE 同一语句内各行的新值互相不可见，若直接全量改会撞 UNIQUE(source, fingerprint)，
--    所以用 DISTINCT ON 每个 hash 只改「最近出现」那一行；多出来的重复行留给日常清理
--    按 last_seen_at 回收，不在这里删数据。
UPDATE alert_sources a
SET fingerprint = a.raw->>'hash',
    updated_at = now()
FROM (
    SELECT DISTINCT ON (s.source, s.raw->>'hash') s.id
    FROM alert_sources s
    WHERE s.source = 'nightingale'
      AND COALESCE(s.raw->>'hash', '') <> ''
      AND s.fingerprint <> s.raw->>'hash'
      AND NOT EXISTS (
          SELECT 1 FROM alert_sources b
          WHERE b.source = s.source AND b.fingerprint = s.raw->>'hash' AND b.id <> s.id
      )
    ORDER BY s.source, s.raw->>'hash', s.last_seen_at DESC, s.id
) pick
WHERE a.id = pick.id;