## 测试

普通测试不联网。集成测试会重建专用测试库中的业务数据，仅可指向本机可丢弃的 `tg_groups_test`，测试账户需要建表及创建临时表权限。切勿传入已有业务环境的连接配置。

- 设置 `TEST_DSN` 为 `test_groups:<password>@tcp(127.0.0.1:55789)/tg_groups_test`，端口可调整。使用 `go test -race -count=1 -v ./...`。Windows 竞态检测需要兼容的 C 编译器和 CGO。缺少编译器时可先运行 `go test -count=1 -cover ./...`，GitHub Actions 在 Linux 独立测试库运行 `-race`。
- 浏览器用例另需在项目根目录执行 `npm --prefix web/tests install --no-save --package-lock=false playwright-core@1.66.0`。额外设置 `CHECK_UI=1`、`CHROME_BIN` 指向本机 Chromium 或 Chrome 可执行文件，即可运行浏览器用例。
- Telegram 通过 httptest 替身模拟，不会在线执行处罚。覆盖成员复核版本、关闭记录后的刷新失败提示、重复事件、失去响应、答题与补验、手动禁言叠加、短时释放、过期任务、429、重启恢复、迁移试跑、登录和权限。上线前仍要使用真正的独立测试机器人在测试群核验平台权限及消息投递。
