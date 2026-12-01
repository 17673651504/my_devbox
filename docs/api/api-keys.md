# API Key

API Key 管理接口用于查询、新增和删除 API Key。

服务地址以实际环境为准，现网为 `https://devstation.myhuaweicloud.com`：

```bash
export DEVSTAGE_API_URL="https://devstation.myhuaweicloud.com"
```

## 调用鉴权

接口使用 AK/SK（IAM5.0）签名调用。

| 请求头 | 说明 |
| --- | --- |
| `X-Sdk-Date` | 请求时间戳，格式 `YYYYMMDD'T'HHMMSS'Z'`，例如 `20260826T123456Z` |
| `Authorization` | `SDK-HMAC-SHA256 Access=<AK>, SignedHeaders=content-type;host;x-sdk-date, Signature=<签名结果>` |
| `Content-Type` | JSON 请求固定为 `application/json` |

签名要点：

1. 请求体先压缩为**紧凑 JSON**（无缩进、无换行），再参与签名；
2. 使用 SK 按华为云 API 签名算法（AWS Signature V4 的华为云扩展）计算签名；
3. 将 `X-Sdk-Date` 与 `Authorization` 放入请求头。

官方签名 SDK：<https://support.huaweicloud.com/devg-apisign/api-sign-sdk-python.html>

## 统一响应格式 {#response}

接口统一返回以下包络，**与沙箱管理 API 的 `{"error": "...", "message": "..."}` 不同**：

```json
{
  "error_code": "0000",
  "error_msg": "success",
  "result": {}
}
```

`error_code` 为 `0000` 表示成功；失败时 `result` 为 `null` 或省略，错误信息在 `error_code`/`error_msg` 中。

## 获取 API Key 列表 {#list}

`GET /open-api-public/v1/relay/api-keys`

无请求参数。

```bash
curl --fail-with-body "$DEVSTAGE_API_URL/open-api-public/v1/relay/api-keys" \
  -H "X-Sdk-Date: $X_SDK_DATE" \
  -H "Authorization: $AUTHORIZATION"
```

响应示例：

```json
{
  "result": [
    {
      "last_used_at": "2026-10-21T08:58:46.728333Z",
      "scope": "devbridge",
      "name": "AISHELL login",
      "created_at": "2026-10-21T08:51:43.850192Z",
      "id": "w3xqds7slifj54bi45rm4xww4e",
      "mask": "devbridge_qENc...SQlJ"
    }
  ],
  "error_msg": "success",
  "error_code": "0000"
}
```

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | API Key ID，删除时使用 |
| `mask` | string | 掩码形式，仅用于识别，例如 `devbridge_qENc...SQlJ` |
| `name` | string | 创建时指定的名称 |
| `scope` | string | 取值范围 `devbox`、`devbridge`；DevBox 场景为 `devbox`。 |
| `created_at` | string | 创建时间（UTC，RFC 3339） |
| `last_used_at` | string | 最近使用时间（UTC，RFC 3339） |

列表不返回完整 API Key。接口未定义分页参数，按一次返回全部匹配项处理。

## 新增 API Key {#create}

`POST /open-api-public/v1/relay/api-key`

| 参数位置 | 参数名 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- | --- |
| Body | `name` | string | 是 | API Key 名称 |
| Body | `scope` | string | 是 | 范围枚举值：`devbox` 或 `devbridge`。DevBox 沙箱管理场景填 `devbox`；DevBridge 隧道场景填 `devbridge`。 |

DevBox 场景使用 `devbox`；`devbridge` 用于 DevBridge 隧道场景，两者不应混用。

```bash
curl --fail-with-body -X POST "$DEVSTAGE_API_URL/open-api-public/v1/relay/api-key" \
  -H "X-Sdk-Date: $X_SDK_DATE" \
  -H "Authorization: $AUTHORIZATION" \
  -H "Content-Type: application/json" \
  -d '{"name":"ci-runner","scope":"devbox"}'
```

响应示例：

```json
{
  "result": {
    "api_key": "devbox_XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX",
    "scope": "devbox",
    "name": "ci-runner",
    "created_at": "2026-10-22T06:44:24.314002Z",
    "id": "2wlk27ldhfuruei74n6vhphywm",
    "mask": "devbox_XXXX...XXXX"
  },
  "error_msg": "success",
  "error_code": "0000"
}
```

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `api_key` | string | **完整 API Key，只在本次响应中出现一次**，之后列表只返回掩码 |
| `id` | string | API Key ID，用于后续删除 |
| `mask` | string | API Key 掩码 |
| `name` | string | 名称 |
| `scope` | string | 范围，与请求一致 |
| `created_at` | string | 创建时间（UTC，RFC 3339） |

## 删除 API Key {#delete}

`POST /open-api-public/v1/relay/api-keys/{keyId}`

| 参数位置 | 参数名 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- | --- |
| Path | `keyId` | string | 是 | API Key ID（列表响应中的 `id`） |

```bash
curl --fail-with-body -X POST "$DEVSTAGE_API_URL/open-api-public/v1/relay/api-keys/$KEY_ID" \
  -H "X-Sdk-Date: $X_SDK_DATE" \
  -H "Authorization: $AUTHORIZATION"
```

成功响应：

```json
{
  "result": null,
  "error_msg": "success",
  "error_code": "0000"
}
```

删除后该 Key 立即失效，使用它的请求会返回鉴权失败。

## 错误码 {#errors}

| `error_code` | 说明 | 处理建议 |
| --- | --- | --- |
| `HD.97420226` | 用户 ID 为空（鉴权信息缺失或不完整） | 检查鉴权信息（AK/SK 请求头） |
| `98310005` | 认证失败（Authentication failed） | 检查 AK/SK、签名与 `X-Sdk-Date` 是否有效 |
| `98310001` | 参数错误（Invalid param error） | 检查 `name`、`scope`、`keyId` 等参数 |
