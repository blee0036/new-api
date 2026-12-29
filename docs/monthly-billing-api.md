# 管理员按月账单 API（Admin Monthly Billing API）

> 适用场景：外部财务系统、成本分摊程序或定时对账脚本，按自然月拉取每个用户每天的美元消费明细。

---

## 1. 接口概览

| 项目 | 说明 |
| --- | --- |
| 请求方法 | `GET` |
| 接口路径 | `/api/usage/monthly-billing` |
| 响应格式 | `application/json; charset=utf-8` |
| 计费币种 | `USD`（固定） |
| 金额口径 | 实际扣费的净额：消费日志扣除的额度（已乘分组倍率）减去退款日志退还的额度，按系统设置「每单位配额」（默认 500000 额度 = 1 USD）换算 |
| 统计时区 | 服务进程的本地时区（由 `TZ` 环境变量决定），不能通过参数指定 |
| 所需权限 | `usage_billing:read` |

---

## 2. 鉴权与权限

### 2.1 所需权限

接口受一项独立权限 `usage_billing:read` 保护，它在权限矩阵中显示为「月度账单 → 查看用户月度账单」。这个接口一次就能返回所有用户的邮箱和消费金额，因此权限规则如下：

- root 天然拥有该权限。
- 管理员默认没有。需要 root 在侧边栏「管理员 → 用户」中编辑该管理员，在「管理员权限」里单独勾选这一项；保存时要通过二次验证。撤销后立即生效。
- 普通用户在任何情况下都不能调用。
- 以下令牌权限都**不包含**本接口：查看全站日志的 `log:read`、充值与订阅管理的 `billing:read`、用户管理的 `user:read`。已经发出去的令牌，不会因为新增本接口而多出访问能力。

### 2.2 认证方式

| 方式 | 请求头 | 要求 |
| --- | --- | --- |
| **个人访问令牌 PAT（推荐）** | `Authorization: Bearer nap_<...>` | 令牌勾选了 `usage_billing:read`，并且令牌所属账号当前拥有这项权限 |
| 面板登录会话 | `Authorization: Bearer <登录后获得的 access token>` | 当前账号拥有这项权限。access token 15 分钟就过期，不适合程序对接 |
| 旧版访问令牌（仅限升级过渡期） | `Authorization: Bearer <旧版令牌>` | 不检查 scope，只要求所属账号拥有这项权限；过渡期结束后停用 |

每个请求都会重新读取账号的角色和权限：令牌所属账号被禁用，或者失去 `usage_billing:read` 后，令牌立即无法调用本接口。PAT 的通用规则见 [authentication.md](authentication.md) 中的「PAT 调用契约」一节。

### 2.3 为对接方创建 PAT

1. 用拥有该权限的账号（root，或已获授权的管理员）登录面板。
2. 打开「安全与访问」页面，在「访问令牌」中点击「创建访问令牌」，只勾选「月度账单 → 查看用户月度账单」。只有当前拥有该权限的账号，才能把它授予令牌。
3. 设置过期时间：默认 30 天，最短 1 小时。也可以设为永不过期，但不建议这样做。创建时需要通过二次验证。
4. 令牌明文只显示一次，请直接保存到对接方的密钥管理系统中。

建议为每个对接系统单独创建一个只含这项权限的令牌，并定期轮换。令牌泄露时，在同一页面撤销即可。PAT 不支持来源 IP 白名单；如果需要限制来源，请在反向代理上配置。

### 2.4 其他安全措施

- PAT 的每次调用都会写入访问审计，包括失败原因，例如 scope 不足或令牌过期。
- 响应带 `Cache-Control: no-store`，不允许浏览器或代理缓存；响应不带 CORS 头，浏览器页面不能跨域调用。
- 按用户限流，与 API 令牌搜索等接口共用同一个计数：默认每 60 秒 10 次，可通过环境变量 `SEARCH_RATE_LIMIT` / `SEARCH_RATE_LIMIT_DURATION` 调整。超出时返回 HTTP `429`，响应体为空，`Retry-After` 头给出需要等待的秒数。
- 只返回对账需要的字段（用户 ID、用户名、邮箱、金额），不返回余额、分组、IP 等其他信息。

---

## 3. 请求参数

### Query 参数

| 参数名 | 类型 | 必填 | 格式 / 说明 | 示例 |
| --- | --- | --- | --- | --- |
| `month` | `string` | **是** | 严格的 7 位 `YYYY-MM`：4 位年份，月份 `01`–`12`。缺失或格式非法时返回 HTTP `400` | `2026-12` |

> **注意**：不接受 `timezone`、`page`、`page_size` 等参数，一次请求直接返回该月所有有消费的用户。

---

## 4. 响应格式

### 4.1 顶层结构

与 new-api 其他管理接口一致：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `success` | `bool` | `true` 表示成功 |
| `message` | `string` | 成功时为空字符串，失败时为错误描述（英文） |
| `message_key` | `string` | 仅失败时返回，错误描述的翻译键 |
| `code` | `string` | 仅部分失败时返回，稳定的错误码，例如 `"INVALID_MONTH"` |
| `data` | `object` | 账单数据，仅成功时返回 |

### 4.2 `data` 字段

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `month` | `string` | 查询的自然月，格式 `YYYY-MM` |
| `currency` | `string` | 固定为 `"USD"` |
| `start_date` | `string` | 返回数据中最早的日期（`YYYY-MM-DD`）；该月没有任何消费时为空字符串 `""` |
| `end_date` | `string` | 返回数据中最晚的日期（`YYYY-MM-DD`）；该月没有任何消费时为空字符串 `""` |
| `total_cost` | `number` | 该月所有用户的 USD 净消费合计，精确等于 `sum(users[*].total_cost)` |
| `users` | `array<UserBilling>` | 每个用户的当月消费；没有数据时为 `[]`，不会是 `null` |

### 4.3 `data.users[]` 字段

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user_id` | `int` | 用户 ID |
| `username` | `string` | 用户名 |
| `email` | `string` | 用户邮箱；没有邮箱时为空字符串 |
| `total_cost` | `number` | 该用户当月的 USD 净消费，精确等于 `sum(daily[*].cost)` |
| `daily` | `array<DailyCost>` | 该用户每天的消费，只包含净额不为 0 的日期 |

### 4.4 `data.users[].daily[]` 字段

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `date` | `string` | 日期（`YYYY-MM-DD`，按服务端时区划分） |
| `cost` | `number` | 该用户当天的 USD 净消费，最多 8 位小数，可能为负数（见 5.2） |

---

## 5. 业务口径与对接约束

编写解析和对账逻辑时，可以依赖以下保证：

1. **金额是实际扣费**
   - 来自消费日志的扣费额度，已经乘过分组倍率，与用户余额实际减少的金额一致。不是未乘倍率的官方原价。
   - 额度按系统设置「每单位配额」换算成美元（默认 500000 额度 = 1 USD），与站点的展示币种无关。修改这项设置会按新值重新换算历史月份。

2. **已扣除退款**
   - 每天的金额 = 当天消费日志的额度合计 − 当天退款日志的额度合计。退款日志来自异步任务（如视频生成）失败后的全额退款、任务结算时退还多扣的部分，以及 Midjourney 任务失败退款。
   - 退款计入**退款发生的那一天**。如果消费在前一天或上个月，而退款在本日，本日的金额可能为负数，用户当月合计也可能为负数。跨月合计始终与用户的实际扣费一致。
   - 错误日志、充值日志和管理操作日志都不计入。

3. **只返回有消费的用户和日期（稀疏数组）**
   - 当天净额为 0 的日期不会出现在 `daily` 中，例如当天消费又当天全额退款。
   - 当月净额为 0 的用户不会出现在 `users` 中。

4. **起止日是实际数据的首末日**
   - `start_date` / `end_date` 是返回数据中最早和最晚的日期，不是固定的 `YYYY-MM-01` 到月底。查询正在进行的当月，或者只有部分日期有流量的月份时，返回实际的首末日。
   - 整月没有数据时，HTTP 仍然返回 `200`，并且 `start_date: ""`、`end_date: ""`、`total_cost: 0`、`users: []`。

5. **排序固定**
   - `users` 按当月 `total_cost` **降序**排列，负数排在最后；金额相同时按 `user_id` **升序**排列。
   - 每个用户的 `daily` 按 `date` **升序**排列（`YYYY-MM-DD` 的字典序就是时间顺序）。

6. **十进制汇总，没有浮点尾差**
   - 服务端用十进制计算：先把每天的额度换算成保留 8 位小数的美元金额，再逐级相加得到用户合计和月合计，所以总额与各项之和精确相等。使用默认的「每单位配额」时，金额最多只有 6 位小数。建议对接方也用十进制类型（如 `Decimal` / `BigDecimal`）做财务汇总。

7. **月边界与时区**
   - 自然月是半开区间 `[本月 1 日 00:00:00, 次月 1 日 00:00:00)`，每一天同样以本地时间零点为界，夏令时切换日也能正确处理。
   - 时区就是服务进程的本地时区。官方 `docker-compose.yml` 设置了 `TZ=Asia/Shanghai`；没有设置 `TZ` 的容器通常是 UTC。多节点部署时，各节点的 `TZ` 应保持一致。

8. **用户信息**
   - `username` 和 `email` 取自用户表的当前值。用户注销账号（软删除）后，仍会返回其用户名和邮箱。
   - 被管理员删除的用户在用户表中已经没有记录，这时 `username` 取其日志中记录的用户名，`email` 为空字符串。

9. **数据来源与前提**
   - 数据来自日志表（配置了 `LOG_SQL_DSN` 时来自日志库，可以是 SQLite、MySQL、PostgreSQL 或 ClickHouse）。
   - 需要在系统设置「日志维护」中开启「记录配额使用量」。关闭期间产生的消费不会被统计，但退款日志仍会写入，因此当月数据会偏低，甚至出现负数。
   - 用「日志维护」中的「清理历史日志」删除的日志，以及超过 ClickHouse 日志保留天数（`LOG_SQL_CLICKHOUSE_TTL_DAYS`）的日志都无法统计，请在清理之前完成对账。
   - 设置 `BATCH_UPDATE_ENABLED=true` 时，消费日志会先排队，再按 `BATCH_UPDATE_INTERVAL`（默认 5 秒）批量写入，所以刚刚发生的请求可能还没有计入。对账请在当天或当月结束后再拉取。

---

## 6. 响应示例

### 6.1 正常响应（有数据）

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
Cache-Control: no-store, no-cache, must-revalidate, private, max-age=0
```

```json
{
  "success": true,
  "message": "",
  "data": {
    "month": "2026-12",
    "currency": "USD",
    "start_date": "2026-12-01",
    "end_date": "2026-12-29",
    "total_cost": 109.02345,
    "users": [
      {
        "user_id": 12,
        "username": "alice",
        "email": "alice@company.com",
        "total_cost": 89.12345,
        "daily": [
          { "date": "2026-12-01", "cost": 12.345 },
          { "date": "2026-12-03", "cost": 76.77845 }
        ]
      },
      {
        "user_id": 34,
        "username": "bob",
        "email": "bob@company.com",
        "total_cost": 20,
        "daily": [
          { "date": "2026-12-29", "cost": 20 }
        ]
      },
      {
        "user_id": 56,
        "username": "carol",
        "email": "carol@company.com",
        "total_cost": -0.1,
        "daily": [
          { "date": "2026-12-02", "cost": -0.1 }
        ]
      }
    ]
  }
}
```

示例中 carol 当月只有一笔退款（上个月提交的任务在 12 月 2 日失败退款），所以金额为负数，排在最后。

### 6.2 正常响应（该月没有数据）

```json
{
  "success": true,
  "message": "",
  "data": {
    "month": "2026-01",
    "currency": "USD",
    "start_date": "",
    "end_date": "",
    "total_cost": 0,
    "users": []
  }
}
```

### 6.3 常见错误响应

| HTTP 状态码 | 场景 | 响应示例 |
| --- | --- | --- |
| `400` | 缺少 `month`，或格式非法（如 `2026-1`、`2026-13`、`2026-12-01`） | `{"success":false,"message":"The month must be in YYYY-MM format","message_key":"The month must be in YYYY-MM format","code":"INVALID_MONTH"}` |
| `401` | 没有提供 `Authorization`，或令牌无效 | `{"success":false,"message":"Unauthorized, invalid access token","message_key":"Unauthorized, invalid access token","code":"AUTH_UNAUTHORIZED"}` |
| `401` | PAT 已过期 | `code` 为 `ACCESS_TOKEN_EXPIRED` |
| `401` | 旧版访问令牌已停用 | `code` 为 `ACCESS_TOKEN_LEGACY_RETIRED` |
| `401` | 令牌所属账号已被禁用 | `code` 为 `AUTH_USER_DISABLED` |
| `403` | 令牌所属账号不是管理员 | `code` 为 `AUTH_INSUFFICIENT_PRIVILEGE` |
| `403` | PAT 没有勾选 `usage_billing:read` | `{"success":false,"message":"The access token lacks the required permission: usage_billing:read","message_key":"The access token lacks the required permission: {{scope}}","message_params":{"scope":"usage_billing:read"},"code":"ACCESS_TOKEN_SCOPE_DENIED"}` |
| `403` | 账号没有 `usage_billing:read` 权限（未获授权或已被撤销） | `{"success":false,"message":"Unauthorized, insufficient privileges","message_key":"Unauthorized, insufficient privileges"}` |
| `429` | 超出限流 | 响应体为空，`Retry-After` 头给出需要等待的秒数 |
| `500` | 数据库查询失败，或「每单位配额」被设置为 0 | `{"success":false,"message":"Failed to query statistics","message_key":"Failed to query statistics"}` |

`message` 是英文描述，可能随版本调整；程序判断请使用 HTTP 状态码和 `code`。

---

## 7. 调用与数据结构参考

### 7.1 cURL

```bash
curl -fsS \
  -H "Authorization: Bearer ${NEW_API_PAT}" \
  "https://<your-domain>/api/usage/monthly-billing?month=2026-12" | jq .
```

### 7.2 Go 结构体定义

```go
type MonthlyBillingEnvelope struct {
	Success bool                 `json:"success"`
	Message string               `json:"message"`
	Code    string               `json:"code,omitempty"`
	Data    MonthlyBillingReport `json:"data"`
}

type MonthlyBillingReport struct {
	Month     string                   `json:"month"`
	Currency  string                   `json:"currency"`
	StartDate string                   `json:"start_date"`
	EndDate   string                   `json:"end_date"`
	TotalCost float64                  `json:"total_cost"`
	Users     []MonthlyBillingUserItem `json:"users"`
}

type MonthlyBillingUserItem struct {
	UserID    int64                     `json:"user_id"`
	Username  string                    `json:"username"`
	Email     string                    `json:"email"`
	TotalCost float64                   `json:"total_cost"`
	Daily     []MonthlyBillingDailyCost `json:"daily"`
}

type MonthlyBillingDailyCost struct {
	Date string  `json:"date"`
	Cost float64 `json:"cost"`
}
```

### 7.3 TypeScript 类型定义

```ts
export interface MonthlyBillingEnvelope {
  success: boolean
  message: string
  message_key?: string
  code?: string
  data?: MonthlyBillingReport
}

export interface MonthlyBillingReport {
  month: string
  currency: 'USD'
  start_date: string
  end_date: string
  total_cost: number
  users: MonthlyBillingUserItem[]
}

export interface MonthlyBillingUserItem {
  user_id: number
  username: string
  email: string
  total_cost: number
  daily: MonthlyBillingDailyCost[]
}

export interface MonthlyBillingDailyCost {
  date: string // YYYY-MM-DD
  cost: number // USD，实际扣费减退款，可能为负数
}
```

### 7.4 Python 调用示例

```python
from decimal import Decimal
import json
import os

import requests

resp = requests.get(
    "https://<your-domain>/api/usage/monthly-billing",
    params={"month": "2026-12"},
    headers={"Authorization": f"Bearer {os.environ['NEW_API_PAT']}"},
    timeout=60,
)
resp.raise_for_status()
# 用 Decimal 解析数字，避免浮点尾差
payload = json.loads(resp.text, parse_float=Decimal, parse_int=Decimal)
assert payload["success"], payload

data = payload["data"]
print(f"Month={data['month']} Range={data['start_date']}..{data['end_date']} Total=${data['total_cost']}")
for user in data["users"]:
    daily_sum = sum((item["cost"] for item in user["daily"]), Decimal(0))
    assert daily_sum == user["total_cost"]
    print(f"  {user['user_id']} {user['email']}: ${daily_sum} ({len(user['daily'])} active days)")
```
