-- 0006_drop_monitor_pins.sql — 下线旧「监控大盘」（Grafana iframe 嵌入），指定展板表不再使用
DROP TABLE IF EXISTS monitor_pins;
