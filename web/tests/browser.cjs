const { chromium } = require("playwright-core");
(async () => {
  const browser = await chromium.launch({
    executablePath: process.env.CHROME_BIN,
    headless: true,
  });
  try {
    const page = await browser.newPage({
      viewport: { width: 1280, height: 800 },
    });
    page.setDefaultTimeout(6500);
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    await page.goto(process.argv[2]);
    await page.locator("input").nth(0).fill("qa");
    await page.locator("input").nth(1).fill("local password");
    await page.getByRole("button", { name: "登录" }).click();
    await page.locator("article").first().waitFor();
    await page.route("**/api/runtime", (r) => r.abort(), { times: 1 });
    await page.evaluate(() =>
      document.dispatchEvent(new Event("visibilitychange")),
    );
    await page.getByText("状态获取失败", { exact: true }).waitFor();
    await page.route(
      "**/api/runtime",
      (r) => r.fulfill({ json: { poll: 0, connections: 1 } }),
      { times: 1 },
    );
    await page.evaluate(() =>
      document.dispatchEvent(new Event("visibilitychange")),
    );
    await page.getByText("等待轮询", { exact: true }).waitFor();
    await page.evaluate(() =>
      document.dispatchEvent(new Event("visibilitychange")),
    );
    await page.getByText("轮询正常", { exact: true }).waitFor();
    await page.route(
      "**/api/applications?*",
      async (route) => {
        const response = await route.fetch();
        const data = await response.json();
        data.items = [
          { chat: -1, uid: 33, id: 19, status: "check", deadline: 1700000000 },
        ];
        await route.fulfill({ response, json: data });
      },
      { times: 1 },
    );
    for (const name of [
      "入群申请",
      "举报申诉",
      "成员增长与活跃",
      "发言排行",
      "邀请统计",
      "违规统计",
      "运行告警",
      "规则历史",
      "群组管理",
      "成员管理",
      "任务队列",
      "群管操作",
      "消息投递",
      "历史群管",
      "后台审计",
      "系统设置",
    ]) {
      await page.getByRole("button", { name, exact: true }).click();
      await page.getByRole("heading", { name, exact: true }).waitFor();
      if (name === "入群申请") {
        const date = await page.evaluate(() =>
          new Date(1700000000000).toLocaleString(),
        );
        await page.getByText(date, { exact: true }).first().waitFor();
        await page
          .getByRole("button", { name: "已核对，转人工" })
          .first()
          .waitFor();
      }
      if (name === "群组管理") {
        await page
          .locator(".el-table")
          .getByText(/消息审核/)
          .first()
          .waitFor();
      }
      if (name === "成员管理") {
        await page.route("**/api/review", async (route) => {
          const body = route.request().postDataJSON();
          if (!body.version || body.id) throw Error("missing member version");
          await route.fulfill({ json: { job: 101 } });
        });
        await page.route("**/api/review-status?id=101", (route) =>
          route.fulfill({
            json: {
              status: "done",
              note: "",
              live: "member",
              reason: "已核对",
              checked: 1,
            },
          }),
        );
        await page.getByRole("button", { name: "重新核对" }).first().click();
        await page.locator(".el-message-box .el-button--primary").click();
        await page.getByText(/成员核对完成.*普通成员/).waitFor();
        await page
          .locator("header [aria-label='刷新']:not(.is-loading)")
          .first()
          .waitFor();
      }
      if (name === "任务队列") {
        await page
          .getByRole("button", { name: "仅关闭任务记录" })
          .first()
          .click();
        await page.getByText(/不会重放操作、解除限制/).waitFor();
        await page.route(
          "**/api/jobs?*",
          (route) => route.fulfill({ status: 503 }),
          { times: 1 },
        );
        const closed = page.waitForResponse((r) =>
          r.url().endsWith("/api/close"),
        );
        await page.locator(".el-message-box .el-button--primary").click();
        if (!(await closed).ok()) throw Error("close failed");
        await page.getByText("已关闭任务记录").waitFor();
        await page.getByText(/操作已提交，但列表刷新失败/).waitFor();
      }
      if (name === "群组管理") {
        await page
          .getByRole("button", { name: "配置", exact: true })
          .first()
          .click();
        await page.getByText("保存规则").waitFor();
        await page.getByText("取消", { exact: true }).click();
        await page.getByRole("button", { name: "按 ID 配置" }).click();
        const box = page.locator(".el-message-box");
        await box.locator("input").fill("-1");
        await box.locator(".el-button--primary").click();
        const save = page.getByRole("button", { name: "保存规则" });
        await save.waitFor();
        await page.getByText("入群申请、举报与公告").click();
        await page.getByPlaceholder("自定义欢迎消息").fill("你好 {name}");
        await page.locator(".el-dialog .el-switch").first().click();
        await page.getByPlaceholder("关键词，如 群规").fill("群规");
        await page.getByPlaceholder("回复内容（纯文本）").fill("请查看置顶");
        await page.getByRole("button", { name: /添加规则/ }).click();
        const second = page.locator(".keyword-row").nth(1);
        await second.locator(".el-select").click();
        await page.getByRole("option", { name: "正则匹配" }).click();
        await second.getByPlaceholder("如 ^查询(.+)$").fill("^查询(.+)$");
        await second.getByPlaceholder("回复内容（纯文本）").fill("编号 $1");
        const sample = page.getByPlaceholder("输入测试消息，不会发送到群里");
        await sample.fill("查询AbC");
        await page.getByRole("button", { name: "测试匹配" }).click();
        await page.getByText("命中第 2 条规则").waitFor();
        await page.getByText("编号 AbC", { exact: true }).waitFor();
        await sample.fill("无匹配");
        await page
          .getByText("编号 AbC", { exact: true })
          .waitFor({ state: "hidden" });
        await page.getByRole("button", { name: "测试匹配" }).click();
        await page.getByText("未匹配到规则").waitFor();
        const result = page.waitForResponse((r) =>
          r.url().endsWith("/api/save"),
        );
        await save.click();
        const response = await result;
        if (!response.ok())
          throw Error("rules save failed: " + (await response.text()));
        await page.getByText("群规则已保存").waitFor();
        await page.getByRole("button", { name: "按 ID 配置" }).click();
        await box.locator("input").fill("-1");
        await box.locator(".el-button--primary").click();
        await page.getByPlaceholder("关键词，如 群规").waitFor();
        if (
          (await page.getByPlaceholder("自定义欢迎消息").inputValue()) !==
          "你好 {name}"
        )
          throw Error("welcome not saved");
        if (
          (await page
            .getByPlaceholder("回复内容（纯文本）")
            .first()
            .inputValue()) !== "请查看置顶" ||
          (await second.getByPlaceholder("如 ^查询(.+)$").inputValue()) !==
            "^查询(.+)$"
        )
          throw Error("keyword reply not persisted");
        await page.locator(".el-dialog .el-switch").first().click();
        let saves = 0;
        await page.route("**/api/save", (route) => {
          saves++;
          const data = route.request().postDataJSON();
          if (!data.confirmOffline) return route.fulfill({ status: 412 });
          return route.fulfill({ json: { offline: true } });
        });
        await save.click();
        await page.getByText("确认离线停用", { exact: true }).waitFor();
        await box.locator(".el-button--primary").click();
        await page.getByText(/已离线关闭群规则/).waitFor();
        if (saves !== 2) throw Error("unexpected offline confirmation count");
      }
    }
    await page.setViewportSize({ width: 375, height: 800 });
    const menu = page.getByRole("button", { name: "打开导航" });
    await menu.focus();
    await page.keyboard.press("Enter");
    const nav = page.getByRole("navigation", { name: "管理导航" });
    await nav.waitFor();
    await page.keyboard.press("Escape");
    await nav.waitFor({ state: "hidden" });
    await menu.click();
    await nav.getByRole("button", { name: "数据概览", exact: true }).click();
    await nav.waitFor({ state: "hidden" });
    await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
    await page.locator("html.dark").waitFor();
    for (const width of [375, 320]) {
      await page.setViewportSize({ width, height: 800 });
      await page.locator(".ring").waitFor();
      if (
        await page.evaluate(
          () => document.documentElement.scrollWidth > innerWidth,
        )
      )
        throw Error("mobile overview overflow");
    }
    await page.getByRole("button", { name: "查看任务" }).click();
    await page.getByRole("heading", { name: "任务队列" }).waitFor();
    await menu.click();
    await nav.getByRole("button", { name: "数据概览" }).click();
    await nav.waitFor({ state: "hidden" });
    await page.locator("article").first().waitFor();
    await page.route(
      "**/api/runtime",
      (route) => route.fulfill({ status: 401 }),
      { times: 1 },
    );
    await page.evaluate(() =>
      document.dispatchEvent(new Event("visibilitychange")),
    );
    await page.getByRole("heading", { name: "登录群管理后台" }).waitFor();
    await page.locator("input").nth(0).fill("qa");
    await page.locator("input").nth(1).fill("local password");
    await page.getByRole("button", { name: "登录" }).click();
    await page.locator("article").first().waitFor();
    await page.getByRole("button", { name: "退出" }).click();
    await page.locator("input").first().waitFor();
    if (errors.length) throw Error(errors.join(" "));
    console.log(
      "Browser login, navigation, rules dialog, mobile overview and logout passed",
    );
  } finally {
    await browser.close();
  }
})().catch((e) => {
  console.error(e);
  process.exit(1);
});
