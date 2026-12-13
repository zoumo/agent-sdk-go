---
name: verify-formal
description: 在修改 SDK 并发契约、锁边界或回调时复查形式化模型、Go 重放与源码覆盖。
---

# 复查 SDK 形式化验证

从[统一指南](../../../verification/README.md)定位场景，按设计合同选取调用方可观察的性质。阅读场景说明和清单，沿源码核对临界区、回调、失败路径和新增写入方。

```sh
mise run verify:formal
mise run verify:formal:corelease
mise run verify:formal:corelease -- mutations
mise run verify:formal:mutations
```

依据[证据与判读](../../../verification/README.md#证据与判读)区分原版缺陷、模型差异和工具失败，按[维护步骤](../../../verification/README.md#维护复核点)复查。保留失败日志和原有判据。
