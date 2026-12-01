# API Key

API Key 是 DevBox 管理面的访问凭证。调用管理 API 时通过请求头 `X-API-Key` 携带，服务端据此识别调用方身份。

## 作用

- 创建、查询、暂停、恢复和删除沙箱；
- 查询模板与规格；

## 权限与范围

- 仅用于管理面请求，不参与沙箱内的数据面操作；
- scope 为 `devbox`；
- 不能用于数据面。

## 获取方式

### 从控制台获取

在 API Key 管理页面创建和管理 API Key：

> **API Key 管理页面**：<https://devstation.connect.huaweicloud.com/space/devbox/apikey>

1. 登录华为云；
2. 进入 API Key 管理页面；
3. 创建 Key 后立即保存完整 Key——页面仅展示一次，列表只显示掩码。

### 通过 API 获取

自动化场景可用 AK/SK 调用 API Key 管理接口，创建、查询或删除 Key，无需先持有 Key。签名方式、接口与字段详见 [API Key 管理 API](./api/api-keys.md)，此处不展开。

## 与沙箱连接凭证的区别

数据面使用创建或连接沙箱时返回的 `connectToken`（配合沙箱 `domain` 与 `relay_token` Cookie），不由 API Key 替代。API Key 用于管理面，连接凭证用于沙箱内通信，二者用途与生命周期不同。

## 安全要求

- 只存放在密钥管理服务或受保护的环境变量中；
- 不写入源码、配置文件、日志或代码仓库；
- 不通过聊天、工单或截图传递；
- 一旦泄露，立即删除并重建新的 API Key。
