# 旧群管数据离线转移

导出程序仅供切换使用，不进入服务镜像。旧环境由临时只读账号执行下列操作。请在受控环境中设置源 Bot 的数字 ID，不传 Token。

1. 使用 MySQL 客户端的本地登录配置访问原库。将 legacy_db 替换为源数据库名称，在 scripts 目录运行示例命令（POSIX shell），生成 UTF-8 文件并限制访问权限。

   ```sh
   umask 077
   (echo "SET @bot = '123456';"; cat export.sql) | mysql --login-path=legacy --default-character-set=utf8mb4 --batch --raw --skip-column-names legacy_db > legacy.jsonl
   ```

2. 在新服务停止时执行 `server check < legacy.jsonl`。检查群组和成员数量，尤其是 review 记录。正式导入使用 `server import < legacy.jsonl`。两条命令都需要指向已经迁移的群管库的 DB_DSN。check 会在事务结束时回滚。相同文件可重复导入，已有来源发生变化时整批回滚。试导入请使用 check，正式迁移只导入停写后的最终快照。
3. 历史操作按摘要保存。不会导出旧验证答案、绑定信息、会话、消息正文或旧 Bot 凭据。旧会话链接不可复用。已经配置的群使用人工审批，不再按套餐批准申请。
4. 尚有禁言或冲突的成员进入复核。仅在管理员确认历史及 Telegram 现状后，才能在 Telegram 处理旧限制，再由后台核对普通成员状态。不得批量解禁。旧审核动作不得自动重放。
5. 核实数量和状态后封存受限备份，撤销临时账号。原库的旧表和已执行迁移记录保留，导入不删除源数据。历史操作或投递结果为 uncertain、unknown 的记录会进入人工复核。
6. 如果旧版群管程序已导入过历史数据，请停服后使用当时的同一份原始导出文件，先运行 `server check`，确认统计后再运行 `server import`。日志中的 `backfilled` 是补齐投递状态的历史操作数，`review` 是本次新增的复核数。程序只补建旧版遗漏的复核任务。已存在、已人工关闭或关闭后已清理的复核任务不会重复创建。试导入不会保存回填结果。旧库中正在取消验证的成员会先进入人工复核，确认已恢复普通权限后不会再要求补验。
