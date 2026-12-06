-- has_ltx：这部片**有没有拿到过 LTX 链接**（来源不限）。
--
-- 为什么要落一个标志位而不是「筛选时现算」：
--
--  1. LTX 链接有两个来源，判定规则完全不同：
--     - LTX 资源库拉回来的磁链 → 表里 source = 'ltx'，SQL 一句就够；
--     - 磁力/评论区里那些**文件名或正文标了 LTX** 的链接 → 判据是
--       quality.LTXMarked（带否定闸，正文要一起看），SQL 写不出来。
--  2. 详情页的「LTX 链接」tab 因为第 2 条，是**每次打开时现场解析评论**的 ——
--     也就是说「这部片有没有 LTX」这个结论本来就是算出来的，不落库就永远是
--     「打开一次算一次」。列表页要按它筛，就必须把它沉淀下来。
--
-- 回填：先把已有的两种来源补标上。
--   - 资源库那批直接按 source 标；
--   - 名字/链接里带 LTX 的那批用 LIKE 粗标一遍（**这里是近似**：Go 侧
--     LTXMarked 还有一道否定闸，会把「坐等LTX」这种否掉；真库量过误判只有
--     个位数，之后每次写磁链都会用精确判据覆盖/补标）。
ALTER TABLE jav_movies ADD COLUMN has_ltx INTEGER NOT NULL DEFAULT 0;

UPDATE jav_movies
SET has_ltx = 1
WHERE id IN (SELECT movie_id FROM jav_magnets WHERE source = 'ltx');

UPDATE jav_movies
SET has_ltx = 1
WHERE id IN (
    SELECT movie_id FROM jav_magnets
    WHERE upper(name) LIKE '%LTX%' OR upper(magnet) LIKE '%LTX%'
);

CREATE INDEX IF NOT EXISTS idx_jav_movies_has_ltx ON jav_movies(has_ltx);
