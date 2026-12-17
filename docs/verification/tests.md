# 测试与验收

## 入口

```sh
make lint        # gofmt + go vet + 外壳模块语法检查
make unit        # 单元用例：Go（cmd/internal/pkg）与外壳单元，不需要 envtest
make smoke       # 真实 CLI 进程冒烟（-tags integration）
make test        # unit + smoke + acceptance，需要 envtest（自动下载并校验 sha512）
make coverage    # 仓级行覆盖率（Go cmd/internal/pkg + 17 个外壳模块），低于 80% 即失败
make acceptance  # 只跑 tests/acceptance 与同目录的外壳验收，一条命令
```

覆盖率按仓级生产可执行源码的行数核算：Go 取 `-coverprofile` 覆盖的 `cmd/internal/pkg` 行，外壳取 Node 覆盖的 `pkg/bff/assets/shell/*.js` 行。测试代码与 `tests/` 不计入；没有任何用例加载的外壳模块按未覆盖计入。门禁用未舍入的命中行/总行数比较，79.99% 失败、恰好 80% 通过；`make coverage` 不下载 envtest，需要支持 `--test-coverage-include-all` 的 Node（24.23+ 或 26.7+）。

外壳单元用例放 `tests/shell/`，以控制面回答的注册表与桌面页投影为输入，断言外壳渲染出的文档，由 `make unit`（或 `make js-unit`）运行。匿名遗留移除的桌面管理区、程序管理两个入口、错误恢复与原请求读回由 `tests/shell/legacyremoval.test.js` 覆盖。浏览器侧的验收用例与 Go 用例同目录（`tests/acceptance/<TC 编号>/shell.test.js`），由 `make acceptance` 运行；`make js-test` 仍可一次跑完两类外壳用例。

验收用例放实现仓 `tests/acceptance/`。目录按行为命名，设计条目在验收目录的 README 映射；历史用例仍保留编号目录名：

| 目录 | 判据 |
|---|---|
| `tests/acceptance/desktop_page_reads_every_source/` | 桌面页四类展示项逐项可读且带来源；通知中心与对象事件一致；卸载应用后其条目不再列出，通知历史不变 |
| `tests/acceptance/desktop_uninstall_cleans_entries/` | 应用卸载只移除其桌面条目；未就绪应用保留条目与原因；组件停用期间的条目在重新启用后先清理再服务 |
| `tests/acceptance/DASH-TC-59/` | 删除两个条目中的一个后应用阶段、副本数与下游不变，剩余条目仍指向该应用 |
| `tests/acceptance/DASH-TC-60/` | 下游工作负载与入口改名后条目仍指向同一应用，可见性与排序不变，解析地址随入口更新 |
| `tests/acceptance/DASH-TC-140/` | 安装声明窗口应用的扩展后两处出现入口，打开为清单默认尺寸且单例聚焦；卸载后入口消失、已打开窗口进入错误态且不能重开，其他应用不受影响 |
| `tests/acceptance/DASH-TC-141/` | 清单缺必填项的组件不就绪且无入口；只声明页面的扩展无窗口入口而页面仍在导航；未声明或未安装的深链不解析、不建窗 |
| `tests/acceptance/DASH-TC-61/` | 打开同一应用的两个窗口，关闭一个后再关闭全部；每次关闭与应用阶段、副本数与下游对象无关 |
| `tests/acceptance/DASH-TC-145/` | 最小化、恢复、最大化、全屏、吸附到左半屏、恢复的状态与恢复边界；未保存时第一次关闭被否决，第二次销毁 |
| `tests/acceptance/DASH-TC-146/` | 单例两个深链只聚焦；多实例两个深链各有实例键；地址随焦点与关闭更新 |
| `tests/acceptance/DASH-TC-147/` | 崩溃与心跳超时进入错误态并可重启且实例键不变；任务栏只显示当前工作区窗口；全程应用阶段与副本数不变 |

这些用例验证实现行为，不替代正式部署后的桌面验收；部署后的桌面终点按 README 的快速开始检查。
