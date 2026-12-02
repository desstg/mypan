-- LTX 后台扫描的记账列：这部片上一次查 LTX 资源库是什么时候。
--
-- # 为什么需要它
--
-- 后台要「空闲时把全库的 LTX 链接铺一遍」（见 jav.ltxSweepOnce）。判据不能是
-- 「jav_magnets 里有没有 source='ltx' 的行」—— 一部片在 LTX 站**没收录**时
-- 也是零行，那样它每轮都会被重新取出来，把 5500 部里「确实没有」的那部分
-- 反复问一遍，白白占着 trawl 唯一的浏览器池。
--
-- 所以记的是**查过的时间**（不是「有没有结果」）：
--   - 从没查过 → 立刻取；
--   - 查过且超过 24 小时 → 再查一次（站方的「待确认 → 已确认」随时在变，
--     确认之后才会有链接，不重查就永远拿不到）；
--   - 24 小时内 → 跳过。
--
-- 空串 = 从没查过。默认空串正好让存量 5500 部全部进入首轮扫描。
ALTER TABLE jav_movies ADD COLUMN ltx_checked_at TEXT NOT NULL DEFAULT '';

-- 首轮扫描要能按「没查过的优先 + 最近看过的优先」取片，索引帮它避开全表扫。
CREATE INDEX IF NOT EXISTS idx_jav_movies_ltx_checked
  ON jav_movies (ltx_checked_at, last_viewed_at);
