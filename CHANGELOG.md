# Changelog

## v0.2.11-test.429-backoff.1 - 2026-12-22

### 本次更新

- 新增精准针对 CloudBase 瞬时限流（`429003` 共享池 TPM 抖动、`429`、`EXCEED_CONCURRENT_REQUEST_LIMIT`、`EXCEED_RATE_LIMIT`、`FUNCTIONS_EXCEED_RESOURCE_LIMIT`）的有界快速指数退避 + 随机抖动（最多 5 次尝试，间隔约 `0.6s / 1.2s / 2.4s / 4.8s` + 0–35% 抖动），不再傻等 `Retry-After: 60`，大幅减少客户端直接报错。
- 严格限制重试边界：不重试 `504` 超时、`5xx`、`401/403`（含 `AI_CHANNEL_NOT_ALLOWED`）、永久额度耗尽（`EXCEED_TOKEN_QUOTA_LIMIT`）或常规 `429`；流式请求仅在尚未收到 `200 text/event-stream` 响应头前重试，保持请求内容完全无损，也不写死切换模型。
- 建议升级（配合已部署的 `aiProxyStream` HTTP 云函数）。

## v0.2.10-test.stream-fn.1 - 2026-12-22

### 本次更新

- 新增可选配置 `stream_function_url`：指向独立的 CloudBase HTTP 云函数（`aiProxyStream`，源码随仓库归档于 `functions/aiProxyStream/`）。配置后 OAuth 请求优先走真 SSE 流式透传通道，消除旧版 `aiProxy` 非流式 90s 硬超时与假流式问题。
- 透传真实上游错误码、脱敏报错详情与缓存命中统计（`prompt_tokens_details.cached_tokens`），不再吞掉 `429` 原因。
- 查明此前频繁 `429` 的根因是腾讯云平台共享模型池 `429003`（`TPM limit 10000000`）瞬时抖动限流（`deepseek-v4.1-flash` 与 `-1017` 共用，而 `hy4-flash` / `hy4` 独立可用）：为 `429003` 增加明确中文提示，并保留 `[upstream_retry_after=60s]` 信息同时将触发的账号冷却封顶为 3 秒，防止整账号被冻结 60 秒连带影响 `hy4-flash` / `hy4`。
- 未配置 `stream_function_url` 时完全回退原有 `function_name: aiProxy` 事件函数路径，向后兼容；同时保留 `v0.2.8` / `v0.2.9` 的数字错误码及超时码状态映射修复。
- 建议升级并配合 `aiProxyStream` HTTP 云函数使用（注意不修改现有 GUI）。

## v0.2.9-test.retry.1 - 2026-12-22

### 本次更新

- 将 `aiProxy` 返回的超时类错误码（如 `ESOCKETTIMEDOUT`、`request_timeout`）映射为 HTTP `504` 而非 `502`。

## v0.2.8-test.ratelimit.1 - 2026-12-22

### 本次更新

- 将内嵌数字错误码（`400..599`）映射为对应 HTTP 状态码并解析内嵌 `retry_after` / `Retry-After`（`429` 不再被报告为 `502`）。

## v0.2.7-test.model-meta.1 - 2026-12-21

### 本次更新

- 修正模型思考等级：混元 4 系列为「不思考 / 高」，DeepSeek V4.1 Flash 系列为「不思考 / 低 / 高 / 最高」，不再显示宿主默认的 8 档通用列表。
- 模型定义继续输出 `context_length`、输入/输出上限、图片输入与工具调用能力；`/v1/models` 的精简由 CPA 内核完成，插件侧提供完整模型定义。
- 建议升级；本次只影响模型元数据展示，不影响已经可用的模型调用。

## v0.2.6-test.quota-card.1 - 2026-12-20

### 本次更新

- 优化额度卡片：顶部仅保留 Token 与生图两条核心进度条，移除重复的总额、剩余、已用额度信息卡。
- 将大额数字改为“10 亿 / 7500 万 / 10 万”紧凑显示，并在两条进度条下直接显示资源包到期日期。
- 近 7 天 Token 用量与资源点消耗继续放在折叠详情中，不再挤占主卡片。
- 仍以腾讯云 `DescribeEnvPostpayPackage` 的 `LeftValue` / `TotalValue` / `ExpireTime` 为官方数据源。

## v0.2.5-test.sdk-channel.1 - 2026-12-20

### 本次更新

- OAuth 账号改为走 CloudBase 官方允许的 SDK 通道：插件按 function-v2 TC3 签名调用同环境 `aiProxy` Event Function，由函数内 `@cloudbase/node-sdk` 调模型。
- 不再直接调用 `/v1/ai/*`；新增 `function_name` 配置（默认 `aiProxy`），旧版 API Key 直连保留为显式回退。
- 插件把云函数的一次性 Chat Completions 结果转换为 OpenAI SSE 流，保留工具调用、推理内容、usage 和请求 ID。
- 已在当前环境部署 `aiProxy` v1.3.3，并通过 `ping` 与真实 `deepseek-v4.1-flash` 对话实测（HTTP 200）。

## v0.2.4-test.error-policy.1 - 2026-12-19

### 本次更新

- `AI_CHANNEL_NOT_ALLOWED` 现在按永久策略拒绝处理，不再触发自动重试或模型切换。
- 错误提示明确说明 CloudBase 成长计划仅允许小程序 SDK、云开发 SDK 等来源，CPA 直连无法绕过。

## v0.2.3-test.balance.1 - 2026-12-19

### 本次更新

- 额度页新增真实资源包余额：读取 `DescribeEnvPostpayPackage` 的 `TotalValue` / `LeftValue`，展示 Token 与生图总额度、剩余额度、已用额度和剩余百分比。
- 保留近 7 天 Token 用量与资源点消耗作为补充；余额查询失败时不再退回用量页冒充余额。

## v0.2.2-test.quota.1 - 2026-12-19

### 本次更新

- 新增 CPA `quota_provider` 支持，凭据详情不再显示「暂不支持额度查询」。
- 使用当前 CloudBase OAuth 临时凭据查询官方近 7 天 Token 用量、本期资源点抵扣、资源包抵扣和按量上报。
- 仅调用腾讯云只读接口，不读取或复制浏览器 Cookie，不伪造资源包剩余余额；Token 为监控采样估算，资源点数据存在 T+1 延迟。

## v0.2.1-test.oauth-display.2 - 2026-12-19

### 本次更新

- 配合 ECPA `0.3.153-test.oauth-short.1` 的标题规则，插件卡片与 OAuth 登录页统一显示 **CloudBase OAuth**，不再重复或缺失 `OAuth` 后缀。
- 安装 ID `cloudbase-oauth`、OAuth Provider `cloudbase-ai`、授权刷新与模型调用逻辑均不变。

## v0.2.1-test.oauth-display.1 - 2026-12-19

### 本次更新

- 插件显示名缩短为 **CloudBase**，OAuth 登录页显示 **CloudBase OAuth**；安装 ID 调整为 `cloudbase-oauth`，避免名称过长。
- 移除卡片上的「云开发 AI 资源包」入口，仅保留检查更新、账号授权、停用、配置等标准操作；OAuth 授权、凭据刷新和模型调用逻辑不变。
- 内部 OAuth Provider 仍为 `cloudbase-ai`，已有授权凭据不需要改名；从旧版迁移时需移除旧 `cloudbase-ai` 安装卡片，避免两个安装 ID 同时显示。

## v0.2.0 - 2026-12-15

### 本次更新

- CloudBase 正式改为标准 CPA OAuth 插件：插件卡片显示「账号授权」，通过腾讯云官方 OAuth 2.0 Web 回调流程登录。
- 授权后自动读取账号下的云开发环境，按环境保存独立账号并注册 `cloudbase/` 模型；未授权时不再显示模型。
- 使用腾讯云临时 SecretId/SecretKey/Token，通过 TC3-HMAC-SHA256 签名调用 CloudBase 文本模型，支持非流式、SSE 流式与 Token 用量统计。
- 临时访问令牌到期前自动刷新，刷新失败时提示重新授权；密钥仅由 CPA 宿主保存在凭据目录，不进入面板、状态接口或日志。
- 面板新增「需账号授权」提示，来源治理日期修正为官方顺延后的 **2026-12-24**。
- 建议升级；旧版 API Key/AccessToken 字段仍可解析，但模型注册需要完成「账号授权」，新用户无需手填密钥。

### 验证

- Go 单元测试覆盖 Web 回调、设备码获取、授权轮询、环境发现、OAuth 凭据解析、账号保存、自动刷新、模型注册、TC3 网关签名及 OAuth 请求执行。
- `v0.2.0-test.20261215.4` 六平台云端构建成功；CPA 8.1.12 已实测 `supports_oauth=true`、授权链接生成、轮询 `wait`、会话取消和未授权模型隐藏。
- 真实腾讯云账号授权需用户在浏览器完成，尚未进行真实上游模型调用。

## v0.2.0-test.20261215.4 - 2026-12-19

- 测试构建：标准 OAuth Web 回调授权、自动环境发现、账号保存与刷新、TC3 签名执行、跨平台凭据路径修复及面板账号展示；六平台构建与 CPA OAuth 注册/启动/轮询/取消实测通过。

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
