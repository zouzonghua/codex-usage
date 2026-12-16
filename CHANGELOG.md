# Changelog

## [0.6.0](https://github.com/zouzonghua/codex-usage/compare/v0.5.1...v0.6.0) (2026-12-16)


### Features

* switch/remove 按账号 ID 自动识别供应商并聚合展示 accounts ([#50](https://github.com/zouzonghua/codex-usage/issues/50)) ([f7dfc4d](https://github.com/zouzonghua/codex-usage/commit/f7dfc4d13e82f28d14740455bbcc2a31b09c2330))
* 切换账号时默认关闭旧 Codex 与 Antigravity 进程 ([#48](https://github.com/zouzonghua/codex-usage/issues/48)) ([bdc1db3](https://github.com/zouzonghua/codex-usage/commit/bdc1db3a020272212ca78c288a2d63d37ac108fa))
* 展示账号套餐与订阅状态 ([#41](https://github.com/zouzonghua/codex-usage/issues/41)) ([b0d4d22](https://github.com/zouzonghua/codex-usage/commit/b0d4d22861011243e34a1a5ab6871093ad8250fd))
* 支持 Antigravity (agy) 多账号管理与切换 ([#45](https://github.com/zouzonghua/codex-usage/issues/45)) ([89627a2](https://github.com/zouzonghua/codex-usage/commit/89627a2011789b1ea068069aade25fdca41729c4))
* 支持 status 聚合展示所有供应商账号与额度进度条 ([#44](https://github.com/zouzonghua/codex-usage/issues/44)) ([66f2db0](https://github.com/zouzonghua/codex-usage/commit/66f2db0a23b690dadc1d97b10060a38b1c5a16e2))
* 支持切换账号前关闭 Codex 会话 ([#39](https://github.com/zouzonghua/codex-usage/issues/39)) ([58ca82c](https://github.com/zouzonghua/codex-usage/commit/58ca82c918031181b75c199008c2712ab7655bd6))
* 新增 Antigravity (agy CLI) 供应商支持 ([#43](https://github.com/zouzonghua/codex-usage/issues/43)) ([500731b](https://github.com/zouzonghua/codex-usage/commit/500731b4292e5321547012294dc91f025377fec5))
* 新增 Gemini 供应商支持及双端多账号管理 ([#42](https://github.com/zouzonghua/codex-usage/issues/42)) ([40c42af](https://github.com/zouzonghua/codex-usage/commit/40c42af1d41e5152b89a99d60c3f088e13a1f9a5))
* 显示所有 Codex 账号额度 ([#38](https://github.com/zouzonghua/codex-usage/issues/38)) ([7aa8575](https://github.com/zouzonghua/codex-usage/commit/7aa85751041c34f3e4ff6659ba1c6a6c9d779999))
* 精简供应商为 Codex/Antigravity 并支持交互登录与多账号隔离查询 ([#46](https://github.com/zouzonghua/codex-usage/issues/46)) ([a1ccfc9](https://github.com/zouzonghua/codex-usage/commit/a1ccfc90b14c67dbfea9462a1142adf8ab24230a))


### Bug Fixes

* 兼容 antigravity-oauth-token 旧凭据文件名并优化 status 分组样式 ([#49](https://github.com/zouzonghua/codex-usage/issues/49)) ([f7bb97a](https://github.com/zouzonghua/codex-usage/commit/f7bb97aa8d17c93120787fe04a56febf9d8a7eef))
* 省略未使用配额的未知重置时间并按模型组排序 Antigravity 窗口 ([#47](https://github.com/zouzonghua/codex-usage/issues/47)) ([61f255c](https://github.com/zouzonghua/codex-usage/commit/61f255c5c6b1942f876df1ee3d2db7cdf6b0e05e))

## [0.5.1](https://github.com/zouzonghua/codex-usage/compare/v0.5.0...v0.5.1) (2026-11-30)


### Bug Fixes

* 提示浏览器登录的 SSH 转发命令 ([#36](https://github.com/zouzonghua/codex-usage/issues/36)) ([a656914](https://github.com/zouzonghua/codex-usage/commit/a65691483f0444fbb18706e19d4dc2d350c19301))

## [0.5.0](https://github.com/zouzonghua/codex-usage/compare/v0.4.1...v0.5.0) (2026-11-30)


### Features

* 支持 Linux CLI 浏览器授权 ([#34](https://github.com/zouzonghua/codex-usage/issues/34)) ([7249360](https://github.com/zouzonghua/codex-usage/commit/72493609b8beb53012c8d14373328a31a9ad7526))

## [0.4.1](https://github.com/zouzonghua/codex-usage/compare/v0.4.0...v0.4.1) (2026-11-30)


### Bug Fixes

* 将设备登录凭据暂存在私有目录 ([#32](https://github.com/zouzonghua/codex-usage/issues/32)) ([91c17c5](https://github.com/zouzonghua/codex-usage/commit/91c17c5de0f5a9de71772d2f273eacf8e56a6b62))

## [0.4.0](https://github.com/zouzonghua/codex-usage/compare/v0.3.2...v0.4.0) (2026-11-30)


### Features

* 支持 Linux CLI 自更新 ([#31](https://github.com/zouzonghua/codex-usage/issues/31)) ([b467edb](https://github.com/zouzonghua/codex-usage/commit/b467edbcc155c6a467e6e9f6797a290148e17b74))
* 支持 Linux CLI 设备登录和删除账号 ([#29](https://github.com/zouzonghua/codex-usage/issues/29)) ([770c3a8](https://github.com/zouzonghua/codex-usage/commit/770c3a8ae648dbae11a5bc9caaf6cf534d733d25))

## [0.3.2](https://github.com/zouzonghua/codex-usage/compare/v0.3.1...v0.3.2) (2026-11-27)


### Bug Fixes

* 发布 Go 版 Linux CLI 二进制 ([#27](https://github.com/zouzonghua/codex-usage/issues/27)) ([ed982f6](https://github.com/zouzonghua/codex-usage/commit/ed982f6428889aeda6705aae378dcab515c8ec38))

## [0.3.1](https://github.com/zouzonghua/codex-usage/compare/v0.3.0...v0.3.1) (2026-11-27)


### Bug Fixes

* 将 Linux CLI 改为 Python 单文件 ([#25](https://github.com/zouzonghua/codex-usage/issues/25)) ([5ace73d](https://github.com/zouzonghua/codex-usage/commit/5ace73dbcca5d9362b6c65b06bbf49ac28b88dbd))

## [0.3.0](https://github.com/zouzonghua/codex-usage/compare/v0.2.2...v0.3.0) (2026-11-27)


### Features

* 发布 Linux CLI 二进制和校验文件 ([#24](https://github.com/zouzonghua/codex-usage/issues/24)) ([440942a](https://github.com/zouzonghua/codex-usage/commit/440942ac820ab41ff975941d6af8ed926aa77b2b))
* 增加 Linux CodexUsage CLI ([#22](https://github.com/zouzonghua/codex-usage/issues/22)) ([97cd730](https://github.com/zouzonghua/codex-usage/commit/97cd7302a12203d0d924caf3c93a0758bc858d7f))

## [0.2.2](https://github.com/zouzonghua/codex-usage/compare/v0.2.1...v0.2.2) (2026-09-19)


### Bug Fixes

* **ci:** 按目标版本重置 Beta 序号 ([#21](https://github.com/zouzonghua/codex-usage/issues/21)) ([2861127](https://github.com/zouzonghua/codex-usage/commit/286112760d700fd14b56b0b32bde6d68b9f028d6))
* 避免取消刷新后错误抑制后续请求 ([#19](https://github.com/zouzonghua/codex-usage/issues/19)) ([a67363a](https://github.com/zouzonghua/codex-usage/commit/a67363a871fdd6030bfbadfceae484f9deb61a19))

## [0.2.1](https://github.com/zouzonghua/codex-usage/compare/v0.2.0...v0.2.1) (2026-09-17)


### Bug Fixes

* **ci:** 去除 Release Please 生成 tag 的组件名前缀 ([#17](https://github.com/zouzonghua/codex-usage/issues/17)) ([7acb34c](https://github.com/zouzonghua/codex-usage/commit/7acb34c597f25b5f38547501f2129826aa472829))

## [0.2.0](https://github.com/zouzonghua/codex-usage/compare/CodexUsage-v0.1.0...CodexUsage-v0.2.0) (2026-09-17)


### Features

* 创建极简 Codex 额度菜单栏应用 ([b87a94d](https://github.com/zouzonghua/codex-usage/commit/b87a94dda9f014fbf338da9c0a8acd1b02bb360a))
