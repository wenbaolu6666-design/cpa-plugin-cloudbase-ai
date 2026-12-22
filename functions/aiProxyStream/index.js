/**
 * aiProxyStream — CloudBase HTTP 函数（原生 Node.js HTTP Server，监听 0.0.0.0:9000）。
 *
 * 目标：
 * 1. 通过 CloudBase 官方 @cloudbase/node-sdk 通道调用同环境 AI+ 模型（/v1/ai/cloudbase/chat/completions），
 *    带 `Accept: text/event-stream` 绕过上游 60s 非流式限制。
 * 2. 当客户端请求 `stream: true` 时，零缓冲逐 chunk 透传真实 SSE 流（真 TTFT，消除假流式与 90s 硬超时）。
 * 3. 当客户端请求 `stream: false` 时，也走上游流式聚合（绕过 60s 限制），并保留 `prompt_tokens_details`（如 `cached_tokens`）。
 * 4. 当上游返回非 2xx（尤其是 429）时，原样返回真实 HTTP 状态码、脱敏后的上游错误正文、requestId
 *    与安全限流响应头（retry-after / x-ratelimit-* / x-cloudbase-request-id），绝不吞掉真实报错。
 * 5. 不改动旧版 Event Function `aiProxy`；本函数完全独立。
 */

"use strict";

const http = require("http");
const tcb = require("@cloudbase/node-sdk");
const openapicommonrequester = require("@cloudbase/node-sdk/dist/utils/tcbopenapicommonrequester");
const { buildCommonOpenApiUrlWithPath } = require("@cloudbase/node-sdk/dist/utils/tcbopenapiendpoint");

const SERVICE_NAME = "aiProxyStream";
const SERVICE_VERSION = "1.0.1";
const PORT = Number(process.env.SCF_HTTP_PORT || process.env.PORT || 9000);
const UPSTREAM_TIMEOUT_MS = 280_000;
const MAX_REQUEST_BYTES = 12 * 1024 * 1024;
const MAX_ERROR_BODY_BYTES = 128 * 1024;
const MAX_MESSAGES = 10_000;
const MAX_TOTAL_MESSAGE_CHARS = 6 * 1024 * 1024;
const MAX_TOOLS = 128;
const MAX_TOOL_CALLS_PER_MESSAGE = 64;
const MAX_TOOL_NAME_LENGTH = 128;
const MAX_MODEL_ID_LENGTH = 64;
const AI_MODEL_GROUP = "cloudbase";
const SSE_KEEPALIVE_MS = 15_000;

const DEFAULT_ALLOWED_MODELS = [
  "hy4-flash",
  "hy4",
  "hy4-preview",
  "hy3",
  "deepseek-v4.1-flash",
  "deepseek-v4.1-flash-1017",
];

const TEXT_ONLY_MODELS = new Set(["hy3"]);
const HY4_LEVELS = ["none", "high"];
const DEEPSEEK_LEVELS = ["none", "low", "high", "max"];
const REASONING_LEVELS = new Map([
  ["hy4", HY4_LEVELS],
  ["hy4-flash", HY4_LEVELS],
  ["hy4-preview", HY4_LEVELS],
  ["hy3", ["none", "low", "high"]],
  ["deepseek-v4.1-flash", DEEPSEEK_LEVELS],
  ["deepseek-v4.1-flash-1017", DEEPSEEK_LEVELS],
]);
const DEEPSEEK_ALIASES = new Map([
  ["minimal", "low"],
  ["medium", "high"],
  ["xhigh", "high"],
  ["ultra", "max"],
]);
const ALLOWED_ROLES = new Set(["system", "user", "assistant", "tool"]);

const SAFE_FORWARD_HEADER_RE = /^(retry-after|x-ratelimit-.*|ratelimit-.*|x-request-id|x-cloudbase-request-id|x-tcb-request-id|x-scf-request-id)$/i;

function isPlainObject(value) {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function allowedModels() {
  const raw = process.env.AI_PROXY_ALLOWED_MODELS;
  if (typeof raw !== "string" || raw.trim().length === 0) {
    return DEFAULT_ALLOWED_MODELS.slice();
  }
  const parsed = raw.split(",").map((s) => s.trim()).filter(Boolean);
  return parsed.length > 0 ? parsed : DEFAULT_ALLOWED_MODELS.slice();
}

function sanitizeText(text, maxLen = 600) {
  if (typeof text !== "string" || text.length === 0) return "";
  let out = text
    .replace(/(bearer\s+)[^\s"',}]+/gi, "$1[REDACTED]")
    .replace(/((?:api[_-]?key|access[_-]?token|secret[_-]?key|secret[_-]?id|token)\s*["']?\s*[:=]\s*["']?)[^\s"',}]+/gi, "$1[REDACTED]")
    .replace(/\bAKID[A-Za-z0-9]{10,}\b/g, "[REDACTED_ID]")
    .replace(/\bsk-[A-Za-z0-9_-]{12,}\b/g, "[REDACTED_KEY]")
    .replace(/https?:\/\/[^\s"'<>]+/gi, "[REDACTED_URL]");
  out = out.replace(/\s+/g, " ").trim();
  return out.length > maxLen ? out.slice(0, maxLen) + "…" : out;
}

function pickSafeHeaders(headers) {
  const out = {};
  if (!headers || typeof headers !== "object") return out;
  for (const [k, v] of Object.entries(headers)) {
    if (!SAFE_FORWARD_HEADER_RE.test(k)) continue;
    const val = Array.isArray(v) ? v.join(", ") : String(v ?? "");
    if (val) out[k.toLowerCase()] = sanitizeText(val, 200);
  }
  return out;
}

function sendJSON(res, statusCode, payload, extraHeaders = {}) {
  if (res.headersSent) {
    if (!res.writableEnded) res.end();
    return;
  }
  const body = JSON.stringify(payload);
  res.writeHead(statusCode, {
    "Content-Type": "application/json; charset=utf-8",
    "Cache-Control": "no-store",
    "Content-Length": Buffer.byteLength(body, "utf8"),
    ...extraHeaders,
  });
  res.end(body);
}

function readJsonBody(req) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let total = 0;
    req.on("data", (chunk) => {
      total += chunk.length;
      if (total > MAX_REQUEST_BYTES) {
        req.destroy();
        const err = new Error(`Request body exceeds ${MAX_REQUEST_BYTES} bytes`);
        err.statusCode = 413;
        err.code = "PAYLOAD_TOO_LARGE";
        reject(err);
        return;
      }
      chunks.push(chunk);
    });
    req.on("end", () => {
      const raw = Buffer.concat(chunks).toString("utf8").trim();
      if (!raw) {
        resolve({});
        return;
      }
      try {
        resolve(JSON.parse(raw));
      } catch {
        const err = new Error("Request body must be valid JSON");
        err.statusCode = 400;
        err.code = "INVALID_JSON";
        reject(err);
      }
    });
    req.on("error", reject);
  });
}

function readStreamWithLimit(stream, maxBytes) {
  return new Promise((resolve, reject) => {
    if (Buffer.isBuffer(stream)) {
      resolve(stream.subarray(0, maxBytes).toString("utf8"));
      return;
    }
    if (typeof stream === "string") {
      resolve(stream.slice(0, maxBytes));
      return;
    }
    if (!stream || typeof stream.on !== "function") {
      resolve(stream ? JSON.stringify(stream).slice(0, maxBytes) : "");
      return;
    }
    const chunks = [];
    let total = 0;
    let truncated = false;
    stream.on("data", (chunk) => {
      const buf = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
      if (total < maxBytes) {
        const slice = buf.subarray(0, maxBytes - total);
        chunks.push(slice);
        total += slice.length;
        if (slice.length < buf.length) truncated = true;
      } else {
        truncated = true;
      }
    });
    stream.on("end", () => {
      const text = Buffer.concat(chunks).toString("utf8");
      resolve(truncated ? text + " [truncated]" : text);
    });
    stream.on("error", reject);
  });
}

function normalizeImagePart(part, index, partIndex) {
  const image = isPlainObject(part.image_url) ? part.image_url : null;
  const url = image && typeof image.url === "string" ? image.url.trim() : "";
  if (!/^https?:\/\/\S+$/i.test(url) && !/^data:image\/[a-z0-9.+-]+;base64,[A-Za-z0-9+/=\s]+$/i.test(url)) {
    return { error: { code: "INVALID_REQUEST", message: `messages[${index}].content[${partIndex}].image_url.url must be http(s) or data:image base64.` } };
  }
  const out = { type: "image_url", image_url: { url } };
  if (image.detail === "low" || image.detail === "high" || image.detail === "auto") {
    out.image_url.detail = image.detail;
  }
  return { part: out, chars: url.length };
}

function normalizeContent(content, index, allowEmpty, role) {
  if (typeof content === "string") return { content, chars: content.length };
  if ((content === null || content === undefined) && allowEmpty) return { content: "", chars: 0 };
  if (Array.isArray(content)) {
    const parts = [];
    let chars = 0;
    let imagePartIndex = -1;
    for (let partIndex = 0; partIndex < content.length; partIndex += 1) {
      const part = content[partIndex];
      if (isPlainObject(part) && part.type === "text" && typeof part.text === "string") {
        parts.push({ type: "text", text: part.text });
        chars += part.text.length;
        continue;
      }
      if (isPlainObject(part) && part.type === "image_url") {
        if (role !== "user") {
          return { error: { code: "IMAGE_INPUT_NOT_SUPPORTED", message: `Image on role "${role}" is not supported.` } };
        }
        const img = normalizeImagePart(part, index, partIndex);
        if (img.error) return { error: img.error };
        parts.push(img.part);
        chars += img.chars;
        if (imagePartIndex < 0) imagePartIndex = partIndex;
        continue;
      }
      const partType = isPlainObject(part) && typeof part.type === "string" ? part.type : "unknown";
      return { error: { code: "INVALID_REQUEST", message: `Unsupported content part type "${partType.slice(0, 24)}".` } };
    }
    if (imagePartIndex < 0) {
      const text = parts.map((p) => p.text).join("\n");
      return { content: text, chars: text.length };
    }
    return { content: parts, chars, imagePartIndex };
  }
  return { error: { code: "INVALID_REQUEST", message: `messages[${index}].content must be a string or content-part array.` } };
}

function normalizeToolCalls(toolCalls, index) {
  if (!Array.isArray(toolCalls) || toolCalls.length > MAX_TOOL_CALLS_PER_MESSAGE) {
    return { error: { code: "INVALID_REQUEST", message: `messages[${index}].tool_calls exceeds limit.` } };
  }
  const out = [];
  let chars = 0;
  for (let i = 0; i < toolCalls.length; i += 1) {
    const call = toolCalls[i];
    const fn = isPlainObject(call) && isPlainObject(call.function) ? call.function : null;
    if (!fn || typeof call.id !== "string" || !call.id || typeof fn.name !== "string" || !fn.name || fn.name.length > MAX_TOOL_NAME_LENGTH) {
      return { error: { code: "INVALID_REQUEST", message: `Invalid tool_call at messages[${index}].tool_calls[${i}].` } };
    }
    const args = typeof fn.arguments === "string" ? fn.arguments : JSON.stringify(fn.arguments ?? {});
    chars += fn.name.length + args.length;
    out.push({ id: call.id, type: "function", function: { name: fn.name, arguments: args } });
  }
  return { toolCalls: out, chars };
}

function normalizeMessage(message, index) {
  if (!isPlainObject(message)) return { error: { code: "INVALID_REQUEST", message: `messages[${index}] must be an object.` } };
  let role = typeof message.role === "string" ? message.role : "";
  if (role.toLowerCase() === "developer") role = "system";
  if (!ALLOWED_ROLES.has(role)) return { error: { code: "INVALID_REQUEST", message: `Unsupported role "${role.slice(0, 24)}".` } };
  const hasToolCalls = role === "assistant" && Array.isArray(message.tool_calls) && message.tool_calls.length > 0;
  const contentRes = normalizeContent(message.content, index, hasToolCalls, role);
  if (contentRes.error) return { error: contentRes.error };
  const out = { role, content: contentRes.content };
  let chars = contentRes.chars;
  if (hasToolCalls) {
    const tc = normalizeToolCalls(message.tool_calls, index);
    if (tc.error) return { error: tc.error };
    out.tool_calls = tc.toolCalls;
    chars += tc.chars;
  }
  if (role === "assistant" && typeof message.reasoning_content === "string" && message.reasoning_content.length > 0) {
    out.reasoning_content = message.reasoning_content;
    chars += message.reasoning_content.length;
  }
  if (role === "tool") {
    if (typeof message.tool_call_id !== "string" || !message.tool_call_id) {
      return { error: { code: "INVALID_REQUEST", message: `messages[${index}] (role tool) requires tool_call_id.` } };
    }
    out.tool_call_id = message.tool_call_id;
  }
  return { message: out, chars, imagePartIndex: contentRes.imagePartIndex };
}

function validateChatRequest(body) {
  if (!isPlainObject(body)) return { status: 400, error: { code: "INVALID_REQUEST", message: "Body must be a JSON object." } };
  const model = typeof body.model === "string" ? body.model.trim() : "";
  if (!model || model.length > MAX_MODEL_ID_LENGTH || !/^[A-Za-z0-9._-]+$/.test(model)) {
    return { status: 400, error: { code: "INVALID_REQUEST", message: "Invalid model id." } };
  }
  const allowList = allowedModels();
  if (!allowList.includes(model)) {
    return { status: 404, error: { code: "MODEL_NOT_ALLOWED", message: `Model "${model}" is not allowed.` } };
  }
  if (!Array.isArray(body.messages) || body.messages.length === 0 || body.messages.length > MAX_MESSAGES) {
    return { status: 400, error: { code: "INVALID_REQUEST", message: "messages must be a non-empty array within limit." } };
  }
  const messages = [];
  let totalChars = 0;
  for (let i = 0; i < body.messages.length; i += 1) {
    const res = normalizeMessage(body.messages[i], i);
    if (res.error) return { status: 400, error: res.error };
    if (typeof res.imagePartIndex === "number" && TEXT_ONLY_MODELS.has(model)) {
      return { status: 400, error: { code: "IMAGE_INPUT_NOT_SUPPORTED", message: `Model "${model}" is text-only.` } };
    }
    totalChars += res.chars;
    if (totalChars > MAX_TOTAL_MESSAGE_CHARS) {
      return { status: 413, error: { code: "INVALID_REQUEST", message: `Conversation too large (${totalChars} chars).` } };
    }
    messages.push(res.message);
  }

  const upstream = { model, messages, stream: true };
  if (body.reasoning_effort != null || body.thinking != null) {
    const levels = REASONING_LEVELS.get(model);
    if (!levels) return { status: 400, error: { code: "INVALID_REQUEST", message: `No reasoning controls for ${model}.` } };
    const mode = body.thinking?.type;
    if (body.thinking != null && (!isPlainObject(body.thinking) || !["enabled", "disabled"].includes(mode))) {
      return { status: 400, error: { code: "INVALID_REQUEST", message: "thinking.type must be enabled or disabled." } };
    }
    let effort = body.reasoning_effort;
    if (levels === DEEPSEEK_LEVELS) effort = DEEPSEEK_ALIASES.get(effort) ?? effort;
    else if (effort === "no_think") effort = "none";
    if (effort != null && !levels.includes(effort)) {
      return { status: 400, error: { code: "INVALID_REQUEST", message: `Supported reasoning_effort for ${model}: ${levels.join(", ")}.` } };
    }
    if (mode && effort != null && (mode === "disabled") !== (effort === "none")) {
      return { status: 400, error: { code: "INVALID_REQUEST", message: "thinking.type conflicts with reasoning_effort." } };
    }
    upstream.thinking = { type: mode ?? (effort === "none" ? "disabled" : "enabled") };
    if (effort != null && effort !== "none") upstream.reasoning_effort = effort;
  }
  if (typeof body.temperature === "number" && Number.isFinite(body.temperature)) {
    if (body.temperature < 0 || body.temperature > 2) return { status: 400, error: { code: "INVALID_REQUEST", message: "Invalid temperature." } };
    upstream.temperature = body.temperature;
  }
  const topP = typeof body.top_p === "number" ? body.top_p : body.topP;
  if (typeof topP === "number" && Number.isFinite(topP)) {
    if (topP < 0 || topP > 1) return { status: 400, error: { code: "INVALID_REQUEST", message: "Invalid top_p." } };
    upstream.top_p = topP;
  }
  const maxTokens = body.max_completion_tokens ?? body.max_tokens ?? body.maxTokens;
  if (maxTokens !== undefined && maxTokens !== null) {
    if (!Number.isInteger(maxTokens) || maxTokens < 1) return { status: 400, error: { code: "INVALID_REQUEST", message: "Invalid max_tokens." } };
    upstream.max_tokens = maxTokens;
  }
  if (Array.isArray(body.tools) && body.tools.length > 0) {
    if (body.tools.length > MAX_TOOLS) return { status: 400, error: { code: "INVALID_REQUEST", message: "Too many tools." } };
    upstream.tools = body.tools.map((t) => ({
      type: "function",
      function: {
        name: String(t?.function?.name || ""),
        description: typeof t?.function?.description === "string" ? t.function.description : "",
        parameters: isPlainObject(t?.function?.parameters) ? t.function.parameters : { type: "object", properties: {} },
      },
    }));
    if (upstream.tools.some((t) => !t.function.name || t.function.name.length > MAX_TOOL_NAME_LENGTH)) {
      return { status: 400, error: { code: "INVALID_REQUEST", message: "Invalid tool definition." } };
    }
    const toolChoice = body.tool_choice ?? body.toolChoice;
    if (toolChoice !== undefined && toolChoice !== null) {
      upstream.tool_choice = toolChoice;
    }
  }
  if (isPlainObject(body.stream_options)) {
    upstream.stream_options = { include_usage: true, ...body.stream_options };
  } else {
    upstream.stream_options = { include_usage: true };
  }
  return {
    upstream,
    clientStream: body.stream === true,
    rawMode: body.use_upstream_non_stream === true,
  };
}

let cachedApp = null;
let cachedEnvId = "";

function getCloudBaseApp() {
  const envId = process.env.TCB_ENV || process.env.SCF_NAMESPACE || "";
  if (!envId) {
    const err = new Error("TCB_ENV is not injected into this HTTP function runtime.");
    err.code = "TCB_ENV_MISSING";
    err.statusCode = 500;
    throw err;
  }
  if (!cachedApp || cachedEnvId !== envId) {
    cachedApp = tcb.init({ env: envId, timeout: UPSTREAM_TIMEOUT_MS });
    cachedEnvId = envId;
  }
  return { app: cachedApp, envId };
}

function buildRuntimeProbe(pathname) {
  return {
    path: sanitizeText(pathname || "/", 120),
    runEnv: process.env.TENCENTCLOUD_RUNENV || "",
    hasTcbEnv: Boolean(process.env.TCB_ENV),
    hasScfNamespace: Boolean(process.env.SCF_NAMESPACE),
    hasSecretId: Boolean(process.env.TENCENTCLOUD_SECRETID),
    hasSecretKey: Boolean(process.env.TENCENTCLOUD_SECRETKEY),
    hasSessionToken: Boolean(process.env.TENCENTCLOUD_SESSIONTOKEN),
    hasCloudBaseApiKey: Boolean(process.env.CLOUDBASE_APIKEY),
    hasTcbSource: Boolean(process.env.TCB_SOURCE),
  };
}

/** 解析上游非 2xx 错误体并脱敏，尽量保留真实限流/容量原因与 requestId。 */
function formatUpstreamError(statusCode, headers, rawBody, elapsedMs) {
  const safeHeaders = pickSafeHeaders(headers);
  let code = String(statusCode || "UPSTREAM_ERROR");
  let message = "";
  let requestId = safeHeaders["x-cloudbase-request-id"] || safeHeaders["x-request-id"] || "";
  let rawType = "";
  if (rawBody) {
    try {
      const parsed = JSON.parse(rawBody);
      if (isPlainObject(parsed.error)) {
        if (parsed.error.code != null) code = String(parsed.error.code);
        if (parsed.error.type != null) rawType = String(parsed.error.type);
        if (typeof parsed.error.message === "string") message = parsed.error.message;
      } else if (typeof parsed.error === "string") {
        message = parsed.error;
      }
      if (!message && typeof parsed.message === "string") message = parsed.message;
      if (code === String(statusCode) && parsed.code != null) code = String(parsed.code);
      if (!requestId && typeof parsed.requestId === "string") requestId = parsed.requestId;
      if (!requestId && typeof parsed.request_id === "string") requestId = parsed.request_id;
    } catch {
      message = rawBody;
    }
  }
  const error = {
    code: sanitizeText(code, 80) || "UPSTREAM_ERROR",
    message: sanitizeText(message || `Upstream returned HTTP ${statusCode}`, 600),
    upstream_status: statusCode,
    elapsed_ms: elapsedMs,
  };
  if (rawType) error.type = sanitizeText(rawType, 80);
  if (requestId) error.requestId = sanitizeText(requestId, 120);
  if (safeHeaders["retry-after"]) error.retry_after = safeHeaders["retry-after"];
  if (Object.keys(safeHeaders).length > 0) error.upstream_headers = safeHeaders;
  return { payload: { error }, extraHeaders: safeHeaders };
}

/** 消费上游 SSE 流并聚合成标准 OpenAI chat.completion JSON（完整保留 reasoning_content、tool_calls、prompt_tokens_details）。 */
async function aggregateSSEToCompletion(stream, fallbackModel) {
  let id = "";
  let created = Math.floor(Date.now() / 1000);
  let model = fallbackModel;
  let role = "assistant";
  let content = "";
  let reasoning = "";
  let finishReason = "";
  let usage = null;
  const toolCallsByIndex = new Map();
  let buffer = "";

  const processLine = (line) => {
    const trimmed = line.trim();
    if (!trimmed.startsWith("data:")) return;
    const data = trimmed.slice(5).trim();
    if (!data || data === "[DONE]") return;
    let obj;
    try {
      obj = JSON.parse(data);
    } catch {
      return;
    }
    if (obj.error) {
      const err = new Error(typeof obj.error === "string" ? obj.error : obj.error.message || "Stream error");
      err.code = obj.error?.code || "STREAM_ERROR";
      err.statusCode = 502;
      throw err;
    }
    if (typeof obj.id === "string" && obj.id) id = obj.id;
    if (typeof obj.created === "number" && obj.created > 0) created = obj.created;
    if (typeof obj.model === "string" && obj.model) model = obj.model;
    if (isPlainObject(obj.usage)) usage = obj.usage;
    const choice = Array.isArray(obj.choices) ? obj.choices[0] : null;
    if (!choice) return;
    if (typeof choice.finish_reason === "string" && choice.finish_reason) finishReason = choice.finish_reason;
    const delta = isPlainObject(choice.delta) ? choice.delta : null;
    if (!delta) return;
    if (typeof delta.role === "string" && delta.role) role = delta.role;
    if (typeof delta.content === "string") content += delta.content;
    if (typeof delta.reasoning_content === "string") reasoning += delta.reasoning_content;
    if (Array.isArray(delta.tool_calls)) {
      for (const tc of delta.tool_calls) {
        const idx = typeof tc.index === "number" ? tc.index : 0;
        let cur = toolCallsByIndex.get(idx);
        if (!cur) {
          cur = { id: "", type: "function", function: { name: "", arguments: "" } };
          toolCallsByIndex.set(idx, cur);
        }
        if (typeof tc.id === "string" && tc.id) cur.id = tc.id;
        if (typeof tc.type === "string" && tc.type) cur.type = tc.type;
        if (isPlainObject(tc.function)) {
          if (typeof tc.function.name === "string") cur.function.name += tc.function.name;
          if (typeof tc.function.arguments === "string") cur.function.arguments += tc.function.arguments;
        }
      }
    }
  };

  for await (const chunk of stream) {
    buffer += Buffer.isBuffer(chunk) ? chunk.toString("utf8") : String(chunk);
    let idx;
    while ((idx = buffer.indexOf("\n")) >= 0) {
      const line = buffer.slice(0, idx);
      buffer = buffer.slice(idx + 1);
      processLine(line);
    }
  }
  if (buffer.trim()) processLine(buffer);

  const toolCalls = Array.from(toolCallsByIndex.entries())
    .sort((a, b) => a[0] - b[0])
    .map(([, v]) => v);
  const message = { role, content: toolCalls.length > 0 && !content ? null : content };
  if (reasoning) message.reasoning_content = reasoning;
  if (toolCalls.length > 0) message.tool_calls = toolCalls;
  const out = {
    id: id || "chatcmpl-stream-" + Date.now().toString(36),
    object: "chat.completion",
    created,
    model,
    choices: [{ index: 0, message, finish_reason: finishReason || (toolCalls.length > 0 ? "tool_calls" : "stop") }],
  };
  if (usage) out.usage = usage;
  return out;
}

async function handleChat(req, res, body) {
  const startedAt = Date.now();
  const validated = validateChatRequest(body);
  if (validated.error) {
    sendJSON(res, validated.status, { error: validated.error });
    return;
  }
  const { upstream, clientStream, rawMode } = validated;
  if (rawMode && !clientStream) {
    upstream.stream = false;
  }

  let app, envId;
  try {
    ({ app, envId } = getCloudBaseApp());
  } catch (err) {
    sendJSON(res, err.statusCode || 500, {
      error: { code: err.code || "TCB_INIT_FAILED", message: sanitizeText(err.message, 400) },
    });
    return;
  }

  let accessToken = "";
  try {
    const credential = await app.auth().getClientCredential();
    accessToken = credential?.access_token || "";
  } catch (err) {
    sendJSON(res, 502, {
      error: {
        code: err?.code || "CREDENTIAL_ERROR",
        message: sanitizeText(`getClientCredential failed: ${err?.message || err}`, 400),
        elapsed_ms: Date.now() - startedAt,
      },
    });
    return;
  }

  const url = buildCommonOpenApiUrlWithPath({
    serviceUrl: app.config.serviceUrl,
    envId,
    path: `/v1/ai/${AI_MODEL_GROUP}/chat/completions`,
    region: app.config.region,
  });

  const headers = {
    "Content-Type": "application/json",
    "Accept-Language": "zh-CN",
    ...(upstream.stream ? { Accept: "text/event-stream" } : { Accept: "application/json" }),
  };

  let upstreamRes;
  try {
    upstreamRes = await openapicommonrequester.request({
      config: app.config,
      data: upstream,
      method: "POST",
      url,
      headers,
      token: accessToken,
      opts: {
        timeout: UPSTREAM_TIMEOUT_MS,
        stream: true,
      },
    });
  } catch (err) {
    const elapsedMs = Date.now() - startedAt;
    const code = sanitizeText(err?.code || "UPSTREAM_TRANSPORT_ERROR", 80);
    const status = /TIMEOUT/i.test(code) ? 504 : 502;
    sendJSON(res, status, {
      error: {
        code,
        message: sanitizeText(err?.message || String(err), 500),
        elapsed_ms: elapsedMs,
      },
    });
    return;
  }

  const { statusCode, headers: upHeaders, body: upStream } = upstreamRes;
  const elapsedHeadersMs = Date.now() - startedAt;
  const contentType = String(upHeaders?.["content-type"] || "");

  const destroyUpstream = () => {
    try {
      if (upStream && typeof upStream.destroy === "function" && !upStream.destroyed) {
        upStream.destroy();
      }
    } catch {
      /* ignore */
    }
  };

  // 上游非 2xx：原样透传真实状态码 + 脱敏正文 + 限流响应头
  if (statusCode < 200 || statusCode >= 300) {
    let rawErr = "";
    try {
      rawErr = await readStreamWithLimit(upStream, MAX_ERROR_BODY_BYTES);
    } catch (e) {
      rawErr = e?.message || "";
    }
    const { payload, extraHeaders } = formatUpstreamError(statusCode, upHeaders, rawErr, Date.now() - startedAt);
    sendJSON(res, statusCode, payload, extraHeaders);
    return;
  }

  // 上游 200 但返回 JSON（可能是错误信封，也可能是非流式成功响应）
  if (contentType.includes("application/json")) {
    let rawText = "";
    try {
      rawText = await readStreamWithLimit(upStream, MAX_REQUEST_BYTES);
    } catch (e) {
      sendJSON(res, 502, { error: { code: "UPSTREAM_READ_ERROR", message: sanitizeText(e?.message || "", 400) } });
      return;
    }
    try {
      const parsed = JSON.parse(rawText);
      if (parsed && (parsed.error || (typeof parsed.code === "string" && parsed.code !== "NORMAL" && !parsed.choices))) {
        const { payload, extraHeaders } = formatUpstreamError(429 === Number(parsed.code) ? 429 : 502, upHeaders, rawText, Date.now() - startedAt);
        sendJSON(res, Number(parsed.code) >= 400 && Number(parsed.code) <= 599 ? Number(parsed.code) : 502, payload, extraHeaders);
        return;
      }
    } catch {
      /* 交由下方原样返回 */
    }
    const safeHeaders = pickSafeHeaders(upHeaders);
    res.writeHead(200, {
      "Content-Type": "application/json; charset=utf-8",
      "Cache-Control": "no-store",
      "X-AIProxy-Elapsed-Headers-Ms": String(elapsedHeadersMs),
      ...safeHeaders,
    });
    res.end(rawText);
    return;
  }

  // 客户端要真 SSE 流式：零缓冲逐 chunk 实时写出，并支持安全边界心跳
  if (clientStream) {
    const safeHeaders = pickSafeHeaders(upHeaders);
    res.writeHead(200, {
      "Content-Type": "text/event-stream; charset=utf-8",
      "Cache-Control": "no-cache, no-transform",
      Connection: "keep-alive",
      "X-Accel-Buffering": "no",
      "X-AIProxy-Streaming": "true",
      "X-AIProxy-TTFB-Headers-Ms": String(elapsedHeadersMs),
      ...safeHeaders,
    });
    if (typeof res.flushHeaders === "function") res.flushHeaders();

    let closed = false;
    let atBoundary = true;
    let keepaliveTimer = setInterval(() => {
      if (closed || res.writableEnded || !atBoundary) return;
      try {
        res.write(": keepalive\n\n");
      } catch {
        closed = true;
      }
    }, SSE_KEEPALIVE_MS);

    const cleanup = () => {
      closed = true;
      if (keepaliveTimer) {
        clearInterval(keepaliveTimer);
        keepaliveTimer = null;
      }
    };

    res.on("close", () => {
      if (!res.writableEnded) {
        cleanup();
        destroyUpstream();
      }
    });

    upStream.on("data", (chunk) => {
      if (closed || res.writableEnded) return;
      const buf = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
      const tail = buf.subarray(Math.max(0, buf.length - 4)).toString("utf8");
      if (tail.endsWith("\n\n") || tail.endsWith("\r\n\r\n")) {
        atBoundary = true;
      } else {
        atBoundary = false;
      }
      const ok = res.write(buf);
      if (!ok && typeof upStream.pause === "function") {
        upStream.pause();
        res.once("drain", () => {
          if (!closed && typeof upStream.resume === "function") upStream.resume();
        });
      }
    });

    upStream.on("end", () => {
      cleanup();
      if (!res.writableEnded) res.end();
    });

    upStream.on("error", (err) => {
      cleanup();
      if (!res.writableEnded) {
        const payload = JSON.stringify({
          error: { code: sanitizeText(err?.code || "UPSTREAM_STREAM_ERROR", 80), message: sanitizeText(err?.message || "stream interrupted", 400) },
        });
        res.write(`data: ${payload}\n\ndata: [DONE]\n\n`);
        res.end();
      }
    });
    return;
  }

  // 客户端要非流式 JSON：消费上游 SSE（已绕过 60s 限制）并聚合返回完整 JSON（保留 cached_tokens）
  try {
    const completion = await aggregateSSEToCompletion(upStream, upstream.model);
    const safeHeaders = pickSafeHeaders(upHeaders);
    sendJSON(res, 200, completion, {
      "X-AIProxy-Aggregated-From-SSE": "true",
      "X-AIProxy-Elapsed-Ms": String(Date.now() - startedAt),
      ...safeHeaders,
    });
  } catch (err) {
    destroyUpstream();
    sendJSON(res, err?.statusCode || 502, {
      error: {
        code: sanitizeText(err?.code || "SSE_AGGREGATE_ERROR", 80),
        message: sanitizeText(err?.message || String(err), 400),
        elapsed_ms: Date.now() - startedAt,
      },
    });
  }
}

const server = http.createServer(async (req, res) => {
  try {
    const parsedUrl = new URL(req.url || "/", `http://${req.headers.host || "localhost"}`);
    const pathname = parsedUrl.pathname || "/";

    if (req.method === "GET" && (pathname === "/" || pathname.endsWith("/ping") || pathname.endsWith("/health"))) {
      const models = allowedModels();
      sendJSON(res, 200, {
        ok: true,
        service: SERVICE_NAME,
        version: SERVICE_VERSION,
        models,
        reasoningLevels: Object.fromEntries(models.filter((m) => REASONING_LEVELS.has(m)).map((m) => [m, REASONING_LEVELS.get(m)])),
        capabilities: { streaming: true, passthroughErrors: true, cacheDetails: true },
        runtimeProbe: buildRuntimeProbe(pathname),
        timestamp: new Date().toISOString(),
      });
      return;
    }

    if (req.method !== "POST") {
      sendJSON(res, 405, { error: { code: "METHOD_NOT_ALLOWED", message: `Unsupported method ${req.method}` } });
      return;
    }

    const body = await readJsonBody(req);
    if (isPlainObject(body) && body.action === "ping") {
      const models = allowedModels();
      sendJSON(res, 200, {
        ok: true,
        service: SERVICE_NAME,
        version: SERVICE_VERSION,
        models,
        reasoningLevels: Object.fromEntries(models.filter((m) => REASONING_LEVELS.has(m)).map((m) => [m, REASONING_LEVELS.get(m)])),
        capabilities: { streaming: true, passthroughErrors: true, cacheDetails: true },
        runtimeProbe: buildRuntimeProbe(pathname),
        timestamp: new Date().toISOString(),
      });
      return;
    }

    await handleChat(req, res, body);
  } catch (err) {
    sendJSON(res, err?.statusCode || 500, {
      error: {
        code: sanitizeText(err?.code || "INTERNAL_ERROR", 80),
        message: sanitizeText(err?.message || "Unexpected error", 400),
      },
    });
  }
});

server.timeout = 0;
server.keepAliveTimeout = 65_000;
server.headersTimeout = 70_000;

server.listen(PORT, "0.0.0.0", () => {
  console.log(`[${SERVICE_NAME}] listening on 0.0.0.0:${PORT} (v${SERVICE_VERSION})`);
});
