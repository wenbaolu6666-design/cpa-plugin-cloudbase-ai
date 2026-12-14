# Changelog

## v0.1.1 - 2026-12-15

### 本次更新

- 新增可选的腾讯云官方用量查询：配置只读 CAM 子账号 SecretId/SecretKey 后，可在「云开发 AI 资源包」面板按需查询近 7 天或 30 天 AI Token 监控采样合计，以及当前计费周期资源点套餐内抵扣、资源包抵扣、按量上报和历史周期用量。
- 使用 TC3-HMAC-SHA256 直连固定 `https://tcb.tencentcloudapi.com`，严格默认关闭、仅按钮触发，不后台自动请求；密钥不进入管理状态、日志或错误文本。
- 新增配置：`official_usage_enabled`、`official_usage_secret_id`、`official_usage_secret_key`、`official_usage_region`、`official_usage_wx_app_id`。
- 建议需要核对真实用量的用户升级到 `v0.1.1`；不启用可选用量查询的用户不受影响。

### 说明

- 成长计划资源包的剩余 Token/图片额度仍无公开 API，面板只展示监控采样估算与资源点用量；官方余额请以云开发控制台为准。

## v0.1.1-test.20261215.1 - 2026-12-15

- 测试构建：新增可选腾讯云官方用量查询与面板按钮，完成 TC3 签名向量、mock TCB API、错误脱敏与面板脚本测试；用于 v0.1.1 发布前验收。

## v0.1.0 - 2026-12-15

### 本次更新

- 首个正式版本：原生 CPA 插件（Go / C ABI / Schema 10，Provider ID `cloudbase-ai`），支持 Windows、Linux、macOS 的 amd64/arm64 六平台。
- 接入二期成长计划 4 个文本模型：`hy4-flash`、`hy4`、`deepseek-v4.1-flash`、`deepseek-v4.1-flash-1017`，默认对外前缀 `cloudbase/`；支持通过 `extra_models` 增加已在云开发控制台启用的模型。
- 支持 `env_id` + 服务端 API Key（或 AccessToken）直连 CloudBase Chat Completions，兼容非流式与 SSE 流式、工具调用、深度思考字段透传和错误提示。
- 新增「云开发 AI 资源包」管理面板：可查看来源治理公告、一期/二期额度与模型对照、文本模型规格、配置状态和本插件本地请求/Token 统计。
- 配置热重载、模型排除规则、凭据脱敏、官方网关域名白名单、禁止跟随重定向、429 `Retry-After` 保留与关机时在途流排空均已处理。
- 建议首次使用及从测试版迁移的用户升级到 `v0.1.0`。

### 使用提醒

- 自 2026-12-21 起来源治理生效：CPA 通过 Server API Key/HTTP 直连属于非允许来源，不抵扣小程序成长计划赠送额度；请在云开发控制台确认资源点套餐并启用对应模型。
- 生图接口不计入 CPA 模型；该端点不支持付费资源点抵扣，第三方直连也不符合来源治理。
- 资源包剩余额度以腾讯云云开发控制台为准，本插件不伪造官方余额。

## v0.1.0-test.20261215.1 - 2026-12-15

### 新增

- 首个测试版本：原生 CPA 插件（Go / C ABI / Schema 10），Provider ID `cloudbase-ai`。
- 接入二期成长计划 4 个文本模型：`hy4-flash`、`hy4`、`deepseek-v4.1-flash`、`deepseek-v4.1-flash-1017`，默认对外前缀 `cloudbase/`，支持 `extra_models` 扩展。
- 支持 `env_id` + 服务端 API Key（或 AccessToken）直连云开发 Chat Completions 接口，支持非流式、SSE 流式、工具调用与错误透传。
- 新增「云开发 AI 资源包」管理面板：展示一期/二期额度与模型、来源治理规则、模型规格、配置脱敏状态和本插件本地请求/Token 统计。
- 代码与错误处理包含来源治理提示、凭据脱敏、禁止跟随重定向、官方网关域名白名单、HTTPS 校验与不自动重试 429/认证失败。
- 关机/静默时会排空在途流式请求，避免卸载动态库时出现悬空回调；模型排除规则同时作用于模型列表、路由与执行器。

### 注意

- 2026-12-21 起来源治理生效：CPA 直连属于非允许来源，不抵扣成长计划赠送额度；请使用资源点套餐并在控制台启用模型。
- 生图模型不注册到 CPA，本插件只代理文本模型。
