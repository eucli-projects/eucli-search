> 归属：[开发工具总索引](../../README.md)

# `verify-security-policy`：安全策略双面判定门禁

已按 `eucli-search` 真实安全边界定型并摘除占位的实心验证门禁（支持 `--root`、`--json`、`--help`），执行全部 `TestSecurityPolicy*` 双面回归集并禁止零用例静默通过：

- **SSRF 守卫与 TUN/Fake-IP 防误杀**：高危字面量私有/环回/云元数据/内网域名及 DNS 重绑定必拦；合法公网域名（含本地 TUN Fake-IP ULA 解析）与显式 `--allow-private-network` 放行不误杀。
- **ZipSlip 路径穿越拦截**：恶意 `../` 与绝对路径插件包必须在落盘前拒绝。
- **全量密钥脱敏**：原始密钥、URL 编码密钥与兄弟供应商密钥均须脱敏，同时不误伤正常正文与链接。
