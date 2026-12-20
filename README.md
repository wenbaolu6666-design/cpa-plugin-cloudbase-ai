# CloudBase OAuth for CLIProxyAPI

独立的 CPA 原生 OAuth 动态插件（Go / C ABI / Schema 10）。通过插件卡片的「账号授权」登录腾讯云，自动读取账号下的云开发环境，把 CloudBase 文本模型以 Chat Completions 协议接入 CPA。

> **重要：先看来源治理规则**
>
> 腾讯云官方《关于“小程序成长计划”AI 资源包调用来源的治理公告》明确自 **2026-12-24** 起收紧免费额度来源。允许来源只有三类：
>
> 1. 小程序基础库（`wx.cloud.extend.AI`）
> 2. 小程序调用云函数 / 云托管（必须传递真实小程序用户身份）
> 3. 云开发控制台
>
> CPA 通过 Server API Key / HTTP 直调 `/v1/ai/*` 属于**非允许来源**，会收到 `AI_CHANNEL_NOT_ALLOWED`。本插件的 OAuth 账号默认改为调用同环境 `aiProxy` Event Function，由函数内 `@cloudbase/node-sdk` 的 `ai.createModel("cloudbase").generateText(...)` 调用模型；旧版 API Key 直连仍受来源治理和套餐限制。

若 `aiProxy` 未部署、函数名配置错误或仍走旧版 HTTP 直连，`AI_CHANNEL_NOT_ALLOWED` 会立即停止并返回明确提示，不再自动重试或切换模型。

官方参考：

- [AI 资源包调用来源治理公告](https://docs.cloudbase.net/ai/ai-inspire-plan-usage-governance)
- [小程序成长计划 AI 资源包](https://docs.cloudbase.net/ai/ai-inspire-plan)
- [小程序成长计划使用指南](https://docs.cloudbase.net/ai/ai-inspire-plan-guide)
- [CloudBase 文本模型 HTTP API](https://docs.cloudbase.net/http-api/ai-model/call-llm)
- [CloudBase 可用模型与能力](https://docs.cloudbase.net/ai/available-models)

## 界面预览

![云开发 AI 资源包管理面板（演示数据）](assets/panel-preview.png)

> 截图为演示数据，用于展示来源治理提示、一期/二期权益对照、模型规格与本地统计布局；实际资源包余额以腾讯云云开发控制台为准。

## 功能

| 能力 | 说明 |
| --- | --- |
| `auth_provider` | 官方 OAuth 2.0 Web 回调账号授权，自动发现环境、保存临时凭据并自动续期 |
| `model_provider` | 已授权环境自动暴露 4 个文本模型，默认前缀 `cloudbase/`；可配置 `extra_models` 增加其他模型 |
| `executor` | OAuth 账号用临时腾讯云凭证按官方 function-v2 TC3 签名调用 `aiProxy` 云函数，由函数内官方 Node SDK 调模型；非流式与 SSE 流式均由插件兼容 |
| `management_api` | 保留受保护的状态接口 `/v0/management/cloudbase-ai/api/state` 与官方用量接口；不再向插件卡片注册资源面板入口 |
| `quota_provider` | 凭据详情用两条进度条展示官方 Token/生图资源包的剩余比例、剩余/总额度和到期时间；折叠区保留近 7 天 Token 用量与资源点消耗 |
| 本地统计 | 记录本次插件加载期间的请求数、成功率与上游 `usage` Token；不伪造官方资源包余额 |
| 官方用量（可选） | 配置只读 CAM 子账号 SecretId/SecretKey 后，可在面板按需查询腾讯云 AI Token 监控采样合计与计费周期资源点用量；默认关闭且不会自动调用 |

Responses 与 Anthropic Messages 由 CPA 内核转换到插件声明的 `chat-completions` 协议。

## 资源包速览

资源包自申请成功之日起 **6 个月有效**，仅限公告允许来源使用。下面额度来自截图与官方成长计划公告，为账号权益总额度，不代表当前剩余量。

| 周期 | 时间范围 | Token 额度 | 图片生成额度 | 当期文本模型 |
| --- | --- | --- | --- | --- |
| 一期 | 2026-01-01 ~ 2026-06-30 | 1 亿 | 1 万张 | `hunyuan-2.0-thinking-20251109`、`hunyuan-2.0-instruct-20251111`、`hunyuan-turbos-latest`、`hunyuan-t1-latest`（已下线） |
| 二期 | 2026-07-01 ~ 2026-12-31 | 10 亿 | 10 万张 | `hy4-flash`、`hy4`、`deepseek-v4.1-flash`、`deepseek-v4.1-flash-1017`、`hy3-preview`（已下线）、`hy4-preview`（已下线）、`hy3`（已下线） |

二期生图模型：`hy-image-v3.5-preview`（`HY-Image-3.0-Plus-4090-Tob-v1.0`、`HY-Image-v3.0-I2I-Tob-v1.0.1` 已下线）。生图接口不支持付费资源点抵扣，且第三方直连不属于来源治理允许来源，因此本插件**不注册生图模型**。

## 接入模型

| 上游模型 ID | 对外默认 ID | 上下文 | 最大输出 | 输入 | 能力 |
| --- | --- | --- | --- | --- | --- |
| `hy4-flash` | `cloudbase/hy4-flash` | 1,048,576 | 65,536 | 文本 + 图片 | 工具调用、深度思考（默认开启） |
| `hy4` | `cloudbase/hy4` | 1,048,576 | 65,536 | 文本 + 图片 | 工具调用、深度思考（默认开启） |
| `deepseek-v4.1-flash` | `cloudbase/deepseek-v4.1-flash` | 1,048,576 | 393,216 | 文本 + 图片 | 工具调用、思考/非思考切换 |
| `deepseek-v4.1-flash-1017` | `cloudbase/deepseek-v4.1-flash-1017` | 1,048,576 | 393,216 | 文本 + 图片 | DeepSeek V4.1 Flash 1017 快照 |

这些模型是静态目录：是否可调用取决于环境是否启用了对应模型、当前套餐与资源点余额，以及调用来源是否符合官方治理规则。`extra_models` 可额外加入模型 ID（英文逗号分隔），但规格与可用性仍以控制台为准。

## 安装

在 EasyCLIProxyAPI 插件商店中搜索 **CloudBase OAuth** 一键安装；或从 [Releases](https://github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/releases) 下载对应平台压缩包并解压，在「插件 → 本地安装」选择 `cloudbase-oauth.dll` / `.so` / `.dylib`；也可手工放入 `<CPA 数据目录>/plugins/<os>/<arch>/`，命名为 `cloudbase-oauth-v<版本>.dll`。

要求：

- CPA 核心 8.1.12 或兼容版本（插件 Schema 10）
- OAuth 账号需要在同一云开发环境部署 `aiProxy` Event Function（Node.js 18.15+，超时 120 秒，依赖 `@cloudbase/node-sdk`）
- 旧版 API Key 直连仍需可用的 CloudBase 网关与资源点套餐

## 配置

## 账号授权（推荐）

1. 安装并启用插件，在插件列表的 CloudBase 卡片点击 **账号授权**。
2. 打开授权链接并在浏览器中登录腾讯云、确认设备授权。
3. 插件自动读取账号下的云开发环境，每个环境生成一个账号；模型按账号注册，随后即可在 CPA 中调用 `cloudbase/hy4-flash` 等模型。

授权使用腾讯云官方 OAuth Web 回调流程（与 CloudBase CLI 相同），临时凭证由 CPA 宿主写入凭据文件并自动刷新；不会读取或复制浏览器 Cookie。`env_id` 通常无需填写；如账号下有多个环境需要固定选择，可在插件配置中填写 `env_id`。

## aiProxy 云函数

OAuth 账号默认使用 `function_name=aiProxy`，通过 CloudBase 官方 function-v2 接口调用同环境 Event Function。该函数在 CloudBase 内部使用 `@cloudbase/node-sdk` 调用模型，从而走官方 SDK 通道；插件仍通过 OAuth 临时 SecretId/SecretKey/Token 完成 TC3 签名，不需要额外保存服务端 API Key。

函数要求：Event Function、入口 `index.main`、Node.js 18.15+、超时 120 秒、内存 256 MB。当前部署使用兼容 Chat Completions、工具调用、图片输入和推理档位的 `aiProxy` v1.3.3 合并依赖包。

以下字段用于旧版 API Key/AccessToken 兼容和高级设置：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `env_id` | 空 | 可选：指定云开发环境 ID（如 `prod-xxxxx`）；留空时账号授权后自动发现账号下的环境 |
| `function_name` | `aiProxy` | OAuth 账号调用的云函数名；留空则回退为旧版 HTTP 直连（成长计划通常会返回 `AI_CHANNEL_NOT_ALLOWED`） |
| `api_key` | 空 | 旧版原始配置字段，仍可解析但不再显示在配置表单；模型注册需要完成「账号授权」 |
| `access_token` | 空 | 旧版原始配置字段，仍可解析但不再显示在配置表单；模型注册需要完成「账号授权」 |
| `region` | `cn` | `cn`（国内 `api.tcloudbasegateway.com`）或 `intl`（海外 `api.intl.tcloudbasegateway.com`） |
| `model_group` | `cloudbase` | CloudBase AI 模型分组（单路径段）；旧分组 `hunyuan-v3` 已随 `hy3` 下线 |
| `model_prefix` | `cloudbase` | 对外模型前缀；留空则直接暴露上游模型 ID |
| `extra_models` | 空 | 可选额外模型 ID，多个用英文逗号分隔；会应用相同前缀 |
| `base_url` | 空 | 可选自定义网关根地址；默认仅允许官方 CloudBase 网关（`*.api.tcloudbasegateway.com` 等）且必须使用 HTTPS，非默认端口会被拒绝 |
| `allow_custom_base_url` | `false` | 高级选项：显式允许非官方 `base_url`，或在回环地址使用 HTTP 做本机模拟测试；开启后请确认目标可信 |
| `request_timeout_seconds` | `600` | 单次上游请求超时秒数 |
| `official_usage_enabled` | `false` | 可选：启用腾讯云官方用量查询；仅在面板点击“查询”时调用，不会后台自动请求 |
| `official_usage_secret_id` | 空 | 可选：腾讯云只读 CAM 子账号 SecretId，仅授予下方最小权限策略中的 3 个 TCB 只读 action |
| `official_usage_secret_key` | 空 | 可选：上述子账号对应的 SecretKey；不要填写主账号密钥 |
| `official_usage_region` | `ap-shanghai` | 目标云开发环境地域，必须与实际环境一致，例如 `ap-shanghai`、`ap-guangzhou`、`ap-beijing` |
| `official_usage_wx_app_id` | 空 | 可选：微信云开发环境的小程序 AppID；`DescribeCurveData` 的微信环境可能要求传入 |

账号授权成功后，还需要：

1. 确认当前环境使用**资源点套餐**（配额制套餐无法抵扣非允许来源调用）。
2. 在控制台「AI → 文本模型」启用要调用的模型。
3. 确认 `env_id` 与网关区域匹配。旧的 `hunyuan-v3` 分组会随 `hy3` 下线，本插件固定使用 `cloudbase` 分组。

## 管理面板

插件卡片不再显示「云开发 AI 资源包」入口，与其它 OAuth 插件保持一致。面板 HTML 与状态接口仍保留在插件内，但不注册为卡片菜单；面板通过受保护的 CPA 管理接口读取数据，在 EasyCLIProxyAPI 内会自动读取注入的管理密钥，外部浏览器需手动填入 CPA 管理密钥。页面包含：

- 来源治理公告提醒与当前是否已生效
- 一期 / 二期权益与模型对照
- 当前接入 CPA 的文本模型与规格
- 本次插件加载期间的请求数、成功/失败和 Token 统计
- 配置状态、脱敏凭据状态与官方控制台跳转链接
- 可选「官方用量」区域：点击“查询近 7 天 / 30 天”后展示 AI Token 监控采样合计、Prompt/Completion Token、当前计费周期资源点抵扣与按量上报

面板资源本身只返回静态 HTML，不包含 API Key、AccessToken 或配置值；所有状态数据都来自需要管理鉴权的 `/v0/management/cloudbase-ai/api/state`，且只返回凭据是否已配置的布尔状态。页面不会自动发起上游模型请求，也不会消耗额度。

## 凭据额度查询

在 CPA 的凭据详情页点击「获取额度」时，插件使用当前 OAuth 临时 SecretId/SecretKey/Token 调用腾讯云只读接口，展示：

- 近 7 天 Prompt / Completion / Total Token 监控采样合计；
- 当前计费周期资源点套餐抵扣、资源包抵扣、按量上报和历史周期抵扣。

Token 与生图剩余额度、到期时间来自腾讯云 `DescribeEnvPostpayPackage` 返回的 `TotalValue` / `LeftValue` / `ExpireTime`，与云开发控制台使用同一官方数据源；卡片顶部只显示两条核心额度进度条，其余用量明细放在折叠区。监控 Token 为采样估算，资源点消耗存在 T+1 对账延迟。

## 可选：腾讯云官方用量查询

默认关闭。凭据额度页已可读取官方剩余额度；本管理面板功能通过腾讯云 TCB API 查询两类辅助信息：

- `DescribeCurveData`：`AITotalTokenNumPkg`、`AIPromptTokenNumPkg`、`AICompletionTokenNumPkg` 监控曲线，按采样点合计估算近 N 天已用 Token（准实时，最小粒度 5 分钟）。
- `DescribeCreditsUsage` + `DescribeEnvAccountCircle`：当前计费周期的资源点套餐内抵扣、资源包抵扣、按量上报与历史周期用量（存在 T+1 对账延迟）。

启用步骤：

1. 在腾讯云 CAM 创建专用只读子账号，授予最小权限（将 Region、UIN、EnvId 替换为实际值）：

```json
{
  "version": "2.0",
  "statement": [
    {
      "effect": "allow",
      "action": [
        "tcb:DescribeCurveData",
        "tcb:DescribeCreditsUsage",
        "tcb:DescribeEnvAccountCircle"
      ],
      "resource": [
        "qcs::tcb:ap-shanghai:uin/100000000000:env/your-env-id"
      ]
    }
  ]
}
```

2. 在插件配置中填写 `official_usage_enabled: true`、`official_usage_secret_id`、`official_usage_secret_key`、`official_usage_region`（微信云开发环境补 `official_usage_wx_app_id`）。
3. 打开插件面板，点击「查询近 7 天」或「查询近 30 天」。插件不会在后台自动请求腾讯云 API。

安全边界：SecretId/SecretKey 只用于向固定地址 `https://tcb.tencentcloudapi.com` 发送 TC3-HMAC-SHA256 签名请求；不跟随重定向，不写入状态接口或日志，错误信息会脱敏。Token 数值为监控采样合计估算，不等同于资源包剩余额度；资源点用量以腾讯云账单与控制台为准。

## 手动验证

```bash
curl http://127.0.0.1:8317/v1/models
```

应出现 `cloudbase/hy4-flash` 等 4 个模型。

```bash
curl http://127.0.0.1:8317/v1/chat/completions \
  -H "Authorization: Bearer <CPA客户端Key>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "cloudbase/hy4-flash",
    "messages": [{"role": "user", "content": "你好"}],
    "stream": false
  }'
```

流式请求需要 `"stream": true`；插件会向上游显式发送 `Accept: text/event-stream`，避免网关 60 秒超时。

## 开发与验证

```bash
gofmt -w .
CGO_ENABLED=0 go test ./internal/...
CGO_ENABLED=0 go vet ./internal/...
node tools/panel.test.cjs
```

跨平台 `c-shared` 动态库统一由 GitHub Actions 构建；本机不要求安装 MinGW 或 clang 工具链。工作流支持手动 `build_only` 测试构建，测试版本号必须写入 `CHANGELOG.md`，不得复用正式版本号。

## 安全边界

- OAuth 凭据由 CPA 宿主保存在凭据目录；插件不把密钥写入面板 HTML、管理接口响应或日志，错误文本会主动脱敏。旧版 API Key / AccessToken 字段同样不会写入面板或状态接口。
- 可选的官方用量 SecretId/SecretKey 同样只在显式点击查询时使用，固定请求 `tcb.tencentcloudapi.com`，不会透出到管理状态接口或错误详情。
- 不跟随 HTTP 重定向，避免凭据跨主机泄露；`base_url` 默认仅允许官方 CloudBase 网关，非官方域名必须显式开启 `allow_custom_base_url`，且仅 HTTPS 或回环 HTTP 可用。
- 不自动重试 429、认证失败或访问拒绝；上游返回的 `Retry-After` 仅作为错误提示透传。
- 请求模型、路由模型保持带前缀的对外 ID；响应体 `model` 归一为实际上游基础模型，便于 CPA 用量统计区分真实模型。
- 管理面板的管理密钥不写入共享 `localStorage`；在 EasyCLIProxyAPI 内由宿主注入，外部浏览器只保存在当前页面内存中。
- 本插件为第三方独立插件，与腾讯、微信无隶属关系。CloudBase 接口、模型与治理规则可能调整，以官方最新文档为准。
