# fork/ — New API 的定制登记册

本仓库是 [New API](https://github.com/QuantumNous/new-api)（AI API 网关）的 fork，在上面做了多组
后端定制：支持多个超级管理员（root）、在 `users` 表记录真实的最近调用时刻、把部门归属从业务库
搬到 `new_api` 库、把手机号也搬进 `new_api.users`、日志记录上游密钥指纹、批量重置用户密码、
按供应关系设优先级、创建 Token 时回带 id 与明文 key、渠道 base_url 带版本前缀。
各组细节见下方「定制清单」。

**定制直接写在源码里，以 `// [FORK]` 标记。** 没有补丁目录，也没有 `git am` 重放步骤。
本文件是唯一的定制登记册：哪几处与上游不同、为什么不同、merge 上游时怎么保住它们。

## 为什么改成直接改源码

早期的做法是 `git format-patch` 导出补丁、升级时 `git am --3way` 重放。它有三个实际代价：

- **补丁与源码树天然会漂**。补丁导出后源码又改过，补丁就再也应用不上。本仓库曾同时存在
  「补丁清单说 15 个」和「源码树只应用了 2 个」的错位状态，读文档的人无法判断真实代码。
- **重放失败要人工分辨「已应用」还是「真冲突」**。`git am` 对已应用的补丁报 `conflict or
  already applied`，与真冲突同一种报错，误判一次就要 `git am --abort` 收拾残局。
- **上游前进后旧补丁整体失效**。补丁记的是导出时的上游上下文，上游一重构，全部补丁同时变红，
  而不是只有真正冲突的那几块变红。

直接改源码之后，merge 时 git 的合并算法按行处理，只有真正重叠的行才冲突。

代价是 `// [FORK]` 标记成了唯一线索，因此每处改动都必须在标记的上一行说清「为什么和上游不同」。

## 仓库布局

```
fork/
└── README.md          # 本文件：定制登记册 + merge 流程
```

构建与验证都不需要额外脚本，用仓库自带的 `Dockerfile`、`Makefile` 即可，见「验证」与「构建镜像」。

上游自带的 `docs/` 与本目录无关，需要的信息都在这里。

### 新增文件放在哪

**新增文件留在它所属的包里，文件名加 `_fork` 后缀**（测试文件是 `xxx_fork_test.go`，
因为 Go 要求 `_test.go` 必须在末尾）：

```
controller/department_fork.go            # 不是 controller/fork/department.go
controller/department_fork_test.go
model/department_fork.go
model/goose_fork.go
```

不建 `controller/fork/` 子目录，原因是 **Go 的包边界是目录**：子目录里的文件即使写
`package controller`，也是另一个包，拿不到 `recordManageAudit`、`parseFlowQuotaTimeRange`
这些上游未导出的符号；包内测试也无法跟随。`_fork` 后缀让文件留在同包，`ls` 一眼可辨，
且对编译、测试、merge 零影响。

改**上游已有文件**的部分仍然靠 `// [FORK]` 标记（见「标记约定」）。

### 数据库迁移（goose）

**PostgreSQL 上需要 AutoMigrate 之外的 schema 变更统一走内嵌 goose 迁移**，当前有两份：
`department` 表与模型策略三张表（`20261204120000_create_model_policies.sql`）；其余表仍由
`migrateDB()` 的 AutoMigrate 建。两者在同一时点执行：`migrateDB()` 先跑 goose，再跑 AutoMigrate。

```
migrations/embed.go                      # //go:embed + 暴露 migrations.Postgres
migrations/postgres/*.sql                # 只有 PG 一份，收录该目录下全部迁移
model/goose_fork.go                      # goose.NewProvider + Up()，消费上面的 FS
```

`runForkMigrations()` 按方言目录整体执行，不认识具体表名：以后新增一张表只要往
`migrations/postgres/` 加一份 SQL，Go 代码一行都不用改。

- **goose 是 Go 库，不是独立容器。** 用 `github.com/pressly/goose/v3` 的 Provider API，
  直接复用 `DB.DB()` 那条连接池。本 fork 单镜像部署，外部迁移容器会让「表是否存在」
  取决于 compose 启动顺序，比 AutoMigrate 更脆弱。
- **只写 PostgreSQL 一份 SQL。** 本 fork 只跑 PG（见「数据库」），所以不写 SQLite / MySQL
  分支——多一份方言 SQL 就多一份要同步维护、却没人验证的东西。`department` 与模型策略三张表
  已从 `migrateDB()` 的 AutoMigrate 列表移除，非 PG 的库会缺这些表；本 fork 不承诺 PG 之外能启动。
  测试库是例外：各测试自己 AutoMigrate 建表，不走 goose。
- **迁移文件名用 `YYYYMMDDHHMMSS_<动词>_<对象>.sql`**，与 `token-master2-dept/migrations/`
  一致，不用 goose 默认的 `00001_` 序号。序号的坑是两人同时加迁移会撞号，而时间戳天然有序。
  已执行的迁移**不能改名、不能改内容** —— goose 用文件名里的版本号记「已应用」。
- **SQL 一律 `IF NOT EXISTS`。** 已在跑的 PG 库里 `department` 表是旧版 AutoMigrate 建的，
  迁移必须在那类库上变成空操作，否则升级即失败。也正因如此，首次切换到 goose 不需要
  baseline 步骤：goose 只是把版本号写进 `goose_db_version`，表本身没变。
- **版本表名是 goose 默认的 `goose_db_version`**，与上游的 GORM 表都不撞名。
- 新增 PG 迁移：往 `migrations/postgres/` 加文件 → 用 `TEST_POSTGRES_DSN` 跑
  `TestForkMigrationsOnPostgres`。没有 PG 实例时这条用例会 SKIP，**不算验证过**。
- **AutoMigrate 管着的表不写迁移。** `logs`、`quota_data`、`redemptions` 都在 `migrateDB()` 的
  AutoMigrate 列表里（独立日志库还有 `migrateLOGDB()` 再补一次），加列本来就在建表/启动时完成；
  再写一份 goose SQL 就是同一列定义两处维护，改 tag 忘了改 SQL 只换来一次多余 `ALTER` 或迁移失败，
  而独立日志库那份 SQL 压根不会被执行（goose 只跑主库）。所以身份快照这几列**只有 GORM tag**，
  升级路径由 `TestForkMigrationsOnPostgres` 的「旧形状表 + AutoMigrate」用例验证。

`fork/README.md` 之外**没有**额外的迁移文档；`token-master2-dept/` 的 goose 迁移与本仓库无关，
那是业务库 `token_master` 的。

## 分支与远端

| 名字 | 作用 |
|---|---|
| `upstream` | 上游 `QuantumNous/new-api`，**只读**，用来 merge |
| `origin` | 自己的 fork `7dragon-ball/new-api`，定制提交推这里 |

`upstream` 不是 clone 自带的，需要手动添加（见下方「上游升级」）。

定制的三个提交，按依赖顺序，每个对应一组：

```
da9b37f5c  feat(fork): 多 root 管理员与 fork 脚手架
ac47e2383  feat(fork): 在 users 表记录真实的最近调用时刻
522c044f9  feat(fork): 部门归属搬进 new_api 库
（第四组「手机号」见下方「四、手机号」小节，第五组「上游密钥指纹」见「五、日志记录上游密钥指纹」；
  第六组「批量重置密码」、第七组「身份快照」、第八组「新建渠道按凭据测试连通性」、
  第九组「供应关系优先级」见对应小节；它们都没有单独的补丁提交哈希，与前三组一起随源码发布。
  后续各组按小节序号编排到「二十五、供应关系停供」。）
```

基线是上游 `6ef123cd5`。这些都是**可直接 merge 的源码改动**，不是补丁。后四组不记短 hash——
提交会跟着 `git commit --amend` / rebase 变，按提交标题 grep 即可。

## 定制清单

### 一、多 root 管理员（`da9b37f5c`）

**上游行为**：`role=100`（root / 超级管理员）在系统里唯一——控制器里有多处硬编码把「root 唯一」
写死，没有任何接口能产出或撤销第二个 `role=100` 账号。

**需求**：管理员可以有多个。产品语义里「管理员」就是 `role=100`，因此需要放开唯一性。

**做法**：不删掉唯一性假设，而是把它换成一个正确的不变量：

> 任何把某个「`role=100` 且状态启用且未软删除」的账号改成非 root、改成禁用、或删除的操作，
> 都要求此刻启用的 root 数 > 1。

守卫在事务内、在任何写之前执行，并锁住整组启用中的 root 行（`SELECT ... FOR UPDATE`，按 id
排序以避免死锁），而不是只做一次 `COUNT`。两个并发请求各自只读计数会双双通过；加行锁后第二个
事务会阻塞到第一个提交，随后读到 1 并被拒绝。

控制器上做最小放开：允许 root 创建 root、允许把普通用户提为 root / 撤销 root。`role=10`（普通
管理员）的 `promote`/`demote` 保持上游行为不变，多 root 走新增的 `grant_root`/`revoke_root`
两个 action，属纯增量。

### 二、最近调用时刻（`ac47e2383`）

**上游行为**：`quota_data.created_at` 在写入时就被抹成整点（`created_at - created_at % 3600`），
所以按用量流水推算「最近一次调用」只能得到 `xx:00`。`users.last_login_at` 是登录时间，不是调用时间。

**做法**：`users` 表新增 `last_called_at`，在已经发生的扣费 UPDATE 里同行写入秒级时间戳，不增加
数据库往返。

**难点是区分「调用」与「非调用」**。同一个 UPDATE 落点承担三类写入：真实计费、管理员充值/兑换码、
任务退款结算。只有第一类算调用。判定方式是看 `request_count`：一次调用必然伴随一次请求数累加，
退款是相反的减法，充值不动请求数。

> **自带控制台不显示这一列。** 本 fork 对 `web/` 的改动只有 i18n 语言包、`static-keys.ts` 的白名单、
> `secure-verification/types.ts` 的 scope 联合类型，以及角色四档展示对齐（见「十六」与「改了哪些文件」），
> 没有为本 fork 新增的管理字段接线，所以 `last_called_at` 仍只供自行开发的管理端读取。

### 三、部门归属（`522c044f9`）

**背景**：部门原本存在业务库 `token_master` 的 `department` 表，与账号数据分离在两个库，任何
「按部门筛选用户」「按部门聚合用量」都要跨库拼装。

**做法**：把部门字典搬进 `new_api` 库（`department` 表 + `users.department_id`），让归属成为账号
自己的属性，筛选与聚合都能在一条 SQL 里完成。

- **有意不加外键**：外键的 RESTRICT 看不见 `deleted_at`，被软删除的用户仍会挡住部门删除。
  「还有几个用户」这条检查由 `DeleteDepartment` 自己数未软删的行。
- **没有外键就得自己保证引用完整性**：删部门与改归属都先 `SELECT ... FOR UPDATE` 锁住部门行
  （`model.LockDepartmentWithTx`），否则「数出 0 个成员 → 删除」与并发的「改归属到本部门」
  会交错，留下指向已删部门的孤儿归属。SQLite 不支持该语法，由它的单写者模型兜底。
- `users.department_id` 声明成 `*int` 而不是 `int`：GORM 零值跳过会让可空 FK 写不进 NULL。
- **不复用 `PUT /api/user/` 改部门**：那是上游自带前端在用的整行替换接口，请求体不带部门时会被
  整行覆盖清空。部门改归属走独立的 `PUT /api/user/:id/department`，且请求体**必须**显式带
  `department_id`（要清空就传 `null`）；字段缺失报错而不是当成清空，避免参数名拼错静默清空部门。
- 部门用量聚合的三个数据源各自聚合成 CTE 再 LEFT JOIN：摊平成多表 JOIN 会做
  `users × tokens × quota_data` 笛卡尔积，有 N 把秘钥的用户用量被放大 N 倍。
- **`department` 表在 PG 上由 goose 迁移建，不在 AutoMigrate 列表里**（见「数据库迁移（goose）」）。
  AutoMigrate 只会加列，改约束与回填数据都做不了，部门表下一步就要加约束与回填，
  所以一次性交给迁移工具。本 fork 不承诺 PG 之外的库，因此没有为其它方言保留 AutoMigrate 兜底。

**发布顺序**：必须先部署含这些接口的新版 BFF，再执行删掉 `token_master.department` 与
`user_profile.department_id` 的 goose 迁移（那是业务库的迁移，在 `token-master2-dept/migrations/`，
与本仓库内嵌的 goose 是两套）。旧版 BFF 仍在读写那两列，列一删就立刻报错。

`new_api` 库这一侧不需要额外步骤：`department` 表与 `users.department_id` 都随新版镜像启动
自动就位（前者由内嵌 goose 迁移建，后者仍由 AutoMigrate 加列）。

### 四、手机号

**背景**：手机号原本存在业务库 `token_master.user_profile`，与账号分属两个 database，建号因此
被拆成两段——先建账号、再补写手机号，第二段失败就是「账号已存在但手机号没有」的半成功状态。

**做法**：`users` 加一列 `phone`（`*string`），建号时与账号同一个 GORM 事务写入。
手机号只是资料字段，**不做唯一性**：多个账号可以填同一号码，列上无任何索引。

```go
Phone *string `json:"phone" gorm:"column:phone"`
```

- **只有这一个 tag，没有格式 CHECK —— 与 `department_id` / `last_called_at` 一致。** 三者都是
  「字段 + AutoMigrate」，业务规则留给应用层。格式校验在 fork / BFF / Web 三层做
  （`^[0-9]{11}$`）。不加 DB 格式约束的理由：`new_api` 的写入方只有本仓库的 Go 代码
  （BFF 的网关库连接池带 `default_transaction_read_only=on`），没有绕过应用层的写入方；
  而加 CHECK 要多一个启动时 DDL、SQLite 测不到、CI 没有测试 job 设 `TEST_POSTGRES_DSN`
  （只有 `quay-publish.yml`），那条验证会永远 SKIP。全仓 `grep 'check:' model/` 零命中。
- **不做唯一性**（2026-12-09 产品决定）：手机号只是资料字段，多个账号填同一号码是正常录入。
  建号与两条编辑路径都不做占用预检、不返回 `PHONE_TAKEN`；与唯一性相关的错误码只剩 `PHONE_INVALID`。
  **回滚注意**：旧镜像的 AutoMigrate 会把 `uk_users_phone` 建回来，若库里已有重号则启动失败，
  回滚前需先清重号。
- **`UpdateWithTx` 的 `Omit` 列表必须含 `"phone"`**：该路径用 `Updates(struct)` 整行覆盖，
  GORM 会写入**非 nil** 指针，不排除就会把调用方快照里的旧号码写回。
- **编辑路径可改手机号，走合并编辑**：`user_management_fork.go` 把 `phone` 当资料列处理 ——
  键不存在完全不动、显式 `null` 清空、字符串按建号同一套 11 位口径归一，格式错误在任何写库
  之前拒掉；不做占用预检（号码不唯一），单列 `Update` 才能把 `nil` 落成 `NULL`。
  改号不推进 `auth_version`、也不要求 step-up：号码在本仓库与 token-master 都不是凭据
  （没有手机号登录/找回，BFF 改号也不申请 proof）；审计 `changed_fields` 里记 `phone`，
  不记值。若将来在任一系统里成为凭据，两侧要同时加 proof。
  **分流认 `role` / `department_id` / `phone` 键，外加一个显式标记 `management_edit: true`**：
  `phone` 单独也认，因为上游整行回写（`EditWithTx`）根本不写 phone，不认就是
  「返回 success 但号码没变」；`display_name` 不单独认 —— 上游控制台保存资料时也发它，
  放进来会把整行回写拖进这条路径，所以只发 `display_name` 的纯资料编辑由 BFF 带
  `management_edit` 标记进入。标记本身不被当成任何字段写入；不带标记的老请求行为不变。
  **进了合并编辑后 `phone` 照写**（与 `display_name` / `remark` 同口径，不像 `department_id`
  那样被当作旧快照忽略）：目前没有客户端同时发 `username` 与 `phone`，真出现时是
  last-write-wins —— 审计只记列名，区分不了「故意改号」与「回写旧快照」。
- **自助改号走 `PUT /api/user/self`**：`UpdateSelf` 把请求体里的 `phone` 交给
  `controller/user_phone_fork.go` 的 `handleSelfPhoneUpdateFork`（`handled=false` 表示回显且带其它字段，
  摘掉 `phone` 后继续原分支），归一后直接写库（不查重），成功后写
  `user.phone_update` 审计（模板见 `controller/audit.go` 与 `web/.../usage-logs/lib/format.ts`）。
  **真实尝试失败同样落审计**：各分支用 `c.Set("security_error_code", ...)` 写错误码，defer 统一
  写 `success:false` 并从上下文取 `code`，覆盖校验失败、字段冲突、限流与写库失败；params 另记
  `change`（`set`/`changed`/`cleared`）与掩码号码 `phone_masked`，便于排查且不落完整号码。
  整对象回填的 phone 回显不写库、不审计。
  产品决定不验短信、不验归属，因此该路径不要求 security proof、不发安全通知；这条口径的前提是
  **phone 只用于展示，不得作为登录、找回或 2FA 因子**——哪天它进入认证链路，必须先补归属验证、
  step-up 与安全通知，不能沿用当前实现。DB 写方仍只有本仓库 Go 代码。
  **该偏离已于 2026-12-09 由 owner 明确确认并按此合入**（`feat/profile-phone`）；属对 OWASP
  ASVS 认证相关要求的书面例外，而不是待办：只要前置条件成立（phone 仅在展示链路），就不补
  step-up / 归属验证 / 安全通知。若前置条件被打破，必须先撤回此例外。
  该例外的残余风险是**改号没有外部感知渠道**（不发通知）：账号被盗后换号不会触发任何用户可见提醒，
  目前的缓解只有「phone 仅展示 + 审计留痕」；前置条件一旦被打破，随 step-up 一并补安全通知。
  - **OWASP 对照记录（ASVS 5.0.0，2026-12-09）**：审查基准为
    [Authentication Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)、
    [Session Management Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)
    以及 ASVS 5.0.0 V6 Authentication / V7 Session Management 中「敏感账户变更应再认证」的要求。
    本路径**未满足**再认证要求，按 owner 决定记为书面例外，不宣称 ASVS 合规；未逐条映射
    requirement ID（将来需要合规声明时先补这份映射，再做完整复核）。
  - **CSRF 论证**：`PUT /api/user/self` 的 body 是 JSON，跨站表单无法构造该方法与 content-type，
    跨源 fetch 会先发预检；会话 Cookie 为 `SameSite=Strict`（`service/auth_session.go`）。
    全局 CORS 是 `AllowAllOrigins=true` + `AllowCredentials=true`（`middleware/cors.go`），
    浏览器按规范拒绝 `Access-Control-Allow-Origin: *` 下的带凭据跨源请求，因此当前不依赖
    CSRF token 不构成可利用缺口。但这是配置组合的副作用，不是显式控制：若改成反射 Origin、
    允许简单请求，或把该端点改为表单可提交的 content-type，必须补 CSRF 控制并重新评估本例外。
  `buildSelfUserData` / `GetSelfUserById` 同时回显 phone（登录与 refresh 响应同样带出），供个人中心展示；
  `web/src/features/profile/types.ts` 的 `UserProfile` 同步加 `phone?: string | null`（前端只读展示）。
- **兼容整对象回填（自助路径）**：`phone` 与库里当前值相同（同为 NULL 也算）时视为回显——单独提交
  当前号码直接成功返回，与其它字段同现则从请求里摘掉后继续原有分支；都不写库、不审计、不消耗额度。
  判定先比原文、再做归一：库里可能存着未归一的旧值（`+86` 前缀、空格），若先严格校验，
  这类用户每次整对象保存都会收到 `PHONE_INVALID`，连其它字段也存不了。
  旧值读取在写事务之外：并发两次改号可能各扣一次额度，且后写者覆盖先写者（号码不唯一，
  没有约束兜底，last-write-wins）；回显是幂等语义，因此不为此加锁。
  只有号码真的变化时才要求 `phone` 单独提交：
  与 `username`、`display_name`、`password`、`sidebar_modules`、`language` 同现返回 `PHONE_CONFLICT`
  （`field` 指出冲突字段），不再按分支优先级只生效一个而静默丢字段。
  唯一例外是空值：`password: ""` / `null` 不算冲突。未知字段（`email`、`id`、`quota` 等）仍按原逻辑
  忽略。
- **`{"phone":null}` 与 `""`、纯空白都表示解绑**：归一为 NULL。
- **改号限流（仅自助路径）**：除回显外的每一次改号尝试（含首次设置、格式非法、与其它字段
  同现的冲突请求）都按用户 ID 限流 5 次/10 分钟，并叠加 20 次/10 分钟的 IP 桶——自助注册默认
  开放、账号可再生，只按用户计数的桶挡不住换账号刷。用户桶拒绝时不再消耗 IP 额度。
  Redis 固定窗口，Redis 不可用时回退进程内计数，超限返回 HTTP 429 + `PHONE_RATE_LIMITED`
  与 `Retry-After`。只有回显（号码与库中相同）不消耗额度，避免整对象回填的客户端保存几次
  资料就被限流；非法与冲突请求同样先扣额度再返回，否则它们既不消耗额度、又要在 defer 里
  同步写审计，已登录账号可用这类请求刷审计日志。
  号码不唯一后，「枚举号码注册状态」不再是风险（任何号码都能填），限流留着是为了限制审计与
  写入的放大。
- **错误码**：`PHONE_INVALID` 由建号与自助路径共用；`PHONE_CONFLICT` / `PHONE_RATE_LIMITED` /
  `PHONE_UPDATE_FAILED` 仅自助路径。前两个与 `CreateUser` 其它业务失败（含「部门不存在」）同一口径：
  HTTP 200 + `success:false`；限流沿用标准 429。`PHONE_UPDATE_FAILED` 只返回固定文案
  `Update failed`，原始 DB 错误只进服务端日志，不回给客户端。web 控制台按 `message_key` 翻译
  （`message` 保持英文），BFF 按 `code` 映射。
- **列与索引：先建后删**：列仍由 AutoMigrate 建。旧唯一索引 `uk_users_phone` 只能靠 goose
  显式 `DROP INDEX`（`migrations/postgres/20261209120000_drop_uk_users_phone.sql`）——
  AutoMigrate 只建索引不删索引，只改 tag 清不掉存量库上的旧索引。这条 DROP 不引用表名，
  空库上也是空操作，所以不踩下面那条禁忌。
  **只对 PostgreSQL 生效，而这正好够用**：goose 迁移是 PG-only（`runForkMigrations` 在非 PG 库
  直接报错）。产品只部署 PG，SQLite 只作为自动化测试的内存库（每次启动都从空库 AutoMigrate，
  从未被旧镜像建过索引），MySQL 不在运行范围，因此**不存在需要清索引的非 PG 存量库**，
  这条 DROP 覆盖了全部真实库。针对 AutoMigrate 所建表的 `ALTER TABLE` 不能放进 goose——
  goose 在 AutoMigrate 之前跑，空库上表还不存在；给它加 `to_regclass` 守卫又会被 goose 记为已应用、
  约束永久缺失。
- **验证记录**：
  - SQLite（默认夹具）：
    `go test ./controller -run 'TestUpdateSelf|TestCreateUser|TestEditingUser|TestNormalizePhoneFork|TestSoftDeleted|TestGetSelfReturnsPhone' -count=1`
    → `ok github.com/QuantumNous/new-api/controller`；`go test ./model -run 'Phone|ForkMigration' -count=1` → `ok`。
    其中 `TestUpdateSelfRejectsInvalidPhone/consumes_quota` 与
    `TestUpdateSelfRejectsMixedPhoneFields` 钉住「非法/冲突请求同样消耗额度，第 6 次返回 429」；
    `TestUpdateSelfAllowsPhoneUsedByAnotherUser` 与 `TestCreateUserAllowsDuplicatePhone` 钉住不查重。
  - 升级路径：`TestPhoneUniqueIndexDroppedByForkMigration` 手建旧的部分唯一索引 →
    `runForkMigrations()` → 断言索引消失、同号两条落库；`TestDropPhoneUniqueIndexMigration`
    是 CI 无 PG 时的离线兜底，只钉 SQL 文本。
  - PostgreSQL：`feat/profile-phone` 时期跑过同一条 controller 命令（`ok ... 21.923s`），但那轮仍
    断言唯一性；手机号不唯一的改动按 owner 决定直接合入，`model` 侧旧断言
    （`TestDuplicateNonEmptyPhoneIsRejected` / `TestPhoneUniqueIndexOnPostgres`）已改为
    `TestDuplicateNonEmptyPhoneIsAllowed`，**发布前必须在本机 PG 上重跑**：
    `TEST_POSTGRES_DSN='postgres://.../newapi_cr_test?sslmode=disable' go test ./model/ ./controller/ -run 'Phone|ForkMigration' -count=1`。
  - MySQL：未实跑。旧 `uniqueIndex` 曾报 `1170`（`*string` 在 MySQL 映射为 TEXT，不能作唯一索引），
    tag 已去掉，但本分支仍未在 MySQL 上验证，不以“三库兼容”口径交付。

### 五、日志记录上游密钥指纹

**上游行为**：日志只把 `other.admin_info.multi_key_index`（密钥在渠道里的位置）记为「这次用了哪把钥匙」。位置不稳定：渠道增删或重排密钥后，同一序号指向另一把，历史日志的掩码、`/reveal` 明文与「按密钥明文反查」的结果全部漂移。

**做法**：写日志时把该次调用所用密钥做 sha256、取前 16 位，写入 `other.admin_info.channel_key_fp`。取的是**日志写入时刻的 `ContextKeyChannelKey`**，不是 `GetNextEnabledKey()` 的返回值——插件类渠道会在选定后把该键改写成刷新后的凭据行，且该行会回写 `channels.key`，所以上下文值才是管理员能从库里读到的那份明文。该键在 `middleware/distributor.go` 里无条件设置（不在 `IsMultiKey` 分支内），因此单密钥渠道与错误日志同样带得上指纹。

**哈希输入不做任何规范化**，连 trim 都不做。两侧输入本来就同源（都是 `channels.key` 里那一行的字节），而 Go 的 `strings.TrimSpace` 与 JS 的 `trim()` 覆盖的字符集不同——U+FEFF 对 JS 是空白、对 Go 不是，U+0085 反过来。加 strip 只会制造两侧永远对不上的指纹，表现是「按密钥搜不到」。

**删除密钥后的归属**：同一次写入里再多落 `other.admin_info.channel_key_masked`——`len(key) >= 16` 取 `MaskTokenKey`（前 4 + 10 星 + 后 4），更短的钥只落全星占位 `***`。渠道密钥是硬删除，密钥一删指纹在库里就再也对不上任何候选，BFF 只能回落 `multi_key_index`，而删除会让下标前移 —— 历史行会显示成**另一把仍在的密钥**，`/reveal` 还会下发那一把的真明文。快照不可逆，只回答「当时是哪把、现在还在不在」，答不了「复制去排障」。

只落脱敏串不落明文：`admin_info` 对 role >= 10 可见，`GET /api/log/` 与 `/api/log/export` 都只挂 `AdminAuth`；落明文等于给运营开一条批量导出全站密钥的后门。两条约束：快照**只做展示**，归属判定仍只认 `channel_key_fp`（前 4 + 后 4 不唯一，当匹配键用会以更粗的粒度复现同一个张冠李戴）；短钥只落全星占位（`MaskTokenKey` 在 9–13 位首尾重叠，9 位只藏 1 位，落进日志接近可还原）。快照**不需要**与 BFF 的 `maskTokenKey` 逐字一致 —— 判「已删除」只看字段是否存在。阈值以上 8 个字符的残余暴露是已知风险，fork 侧保护做在 `AppendChannelKeyFingerprint` 里而不是改全局 `MaskTokenKey`（它还服务 `/api/token/` 列表）。

**已知缺口**：删除密钥后按该钥明文搜不到（指纹没有可比对象，只能靠快照展示）；升级前的日志没有这两个字段；JSON 数组形式的渠道密钥（Vertex 等服务账号）不参与反查，并且**有快照的行也 reveal 不出明文**——上游算指纹/掩码用的是 `json.RawMessage` 原文，BFF 手里是重新 `stringify` 的紧凑形态，两者字节本来就不同，所以这类渠道只能用「序号越界」判已删除，不能用快照比对；任务退款/差额结算日志（`RecordTaskBillingLog`）只有 `context.Context`，不带指纹。详见 `fork/design-channel-key-fingerprint.md`。

**发布顺序**：先发含此改动的新 API 镜像，再发按指纹搜索、按快照判定「已删除」的 BFF（两个字段同一批写入，BFF 读之前只是多落几个字节）。反过来的表现是「按密钥搜永远空页」，不报错。

### 六、批量重置用户密码

**需求**：一次 step-up 授权覆盖一批账号（现场交付默认密码、集中回收账号），任一目标不可重置则
整批回滚、零写入、不返回任何密码。**禁用状态的账号也属于可重置目标**：现场流程是先禁用该回收的
账号、再统一改密，若把 `status` 当拒绝条件，管理员就得先启用一遍再禁用回去。

**做法**：`POST /api/user/batch/reset_password`，body 是 `ids` 数组（≤100），响应逐条返回新密码。
新增 scope `admin.user.password.batch_reset`，context 是「升序去重后的完整 id 集合」，所以一份
proof 只能用在签发时确认的那一批账号上。逐目标沿用 `canManageTargetRole`；进事务后按 id 升序
加锁（固定顺序防死锁），锁内重读 `role`/`deleted_at` 再授权一次（`status` 有意不重读，禁用账号
允许被重置，且重置不会改动 `status`）——事务外那次预检只用于尽早拒绝，不构成授权保证。密码 8 位、必含大写/小写/数字、`crypto/rand` 生成、
`HashAccountPassword` 散列；散列在事务外算完，事务里只写 `auth_version`（先）与 `password`（后）。

**已知代价**（有意接受，不修）：

| 现象 | 说明 |
|---|---|
| 8 位密码熵约 47 bit | 明确的产品要求。后端生成、不进日志、重置后吊销浏览器会话，降低撞库价值。 |
| 禁用账号也能被重置 | 有意为之（见「需求」）。重置只换凭据、不碰 `status`，所以不会顺手把账号启用回来。 |
| 重置密码踢不掉现有 PAT | `user_access_tokens` 没有 auth version 列，PAT 鉴权不与版本号比较。要连带撤销只能物理删令牌。与上游三条改密路径一致。 |
| 回滚不是完全无痕 | `IncrementUserAuthVersionWithTx` 在写库前就发了 Redis pending fence，事务回滚后 fence 只能等 TTL 过期（见「测试覆盖不到」第 6 条）。 |
| 请求不幂等 | 响应丢了，密码就只剩已改掉的散列；proof 单次使用，重放会被拒。调用方不得盲目重试。 |

**本仓库前端未接入**：接口只对 BFF / 脚本开放（与 `last_called_at`、部门接口相同）。审计 action
`user.batch_password_reset` 也没登记进 `web/src/features/usage-logs/lib/format.ts` 的
`AUDIT_TEMPLATES`，控制台审计列表显示原始英文（与 `department.*` 一致）。

### 七、身份快照（`feat/identity-snapshot` 的四个提交）

**需求**：用户、部门、渠道都是**硬删除**（或改名）。删掉之后，历史日志/用量/兑换记录再没有任何地方
能回答「当时是谁、哪个部门、哪个渠道」。所以要在产生数据的那一刻把名字抄一份存进去。

**做法**：写入时抄名字，查询直接显示，不回查当前状态。

- **热路径零查库**：鉴权中间件把 `display_name` / `department_name` 从用户缓存写进 gin 上下文
  （`UserBase.WriteContext` → `constant.ContextKeyUserDisplayName` / `ContextKeyUserDepartmentName`）；
  分发中间件写渠道名。写日志/用量时只读上下文，一次额外查询都不发。
- **缓存必须带名字**：`UserBase` 新增 `DisplayName` / `DepartmentName` 两个**值**字段，
  `userCacheSchemaVersion` 升到 3，`user_auth_cache.go` 的内联 Lua 把两列连同 MAC/版本号整份写入。
  部门名只能按 `user.DepartmentId` 查字典表，所以「写缓存」与「冷启动返回」共用
  `baseUserWithDepartment`——三条旁路（populate / update / 冷启动）任何一条漏了，都会把部门名冲成空串。
  部门 **id 不进** `UserBase`：`PublishUserAuthCache` 用 `*a == *b` 判断元数据是否还在变，
  指针字段会让它永远判成在变，重试三次后报错。
- **没有请求上下文的路径**（任务计费、充值回调、系统日志）按 `userId` 从用户缓存取
  （`identitySnapshotForUser`），不额外查库。
- **放哪里**：`logs.display_name` / `logs.department` / `logs.channel_name`（同机制还有
  `logs.channel_tag` / `logs.token_owner`，取 `channels.tag` 与 `tokens.owner`），
  `quota_data.display_name` / `quota_data.department`，
  `redemptions.used_username` / `redemptions.used_display_name`。全列 TEXT：源列宽度不统一
  （`users.display_name` 的 20 字上限只在请求校验层，OAuth 注册绕过它；`channels.name` 根本没限），
  快照列收窄会让超长名字的 INSERT 失败，而 `createLog` 只记 error → 静默丢日志。
- **身份进聚合键**：`quota_data` 的聚合键加了 `display_name`/`department`，所以改名前后是两行，
  历史不会被改后的名字覆盖。键的唯一定义是 `model/usedata.go` 的 `quotaDataKeyParts()`：
  内存分桶键与两条 upsert 判据（`Find` 的 Where、`UPDATE` 的 Where）都由它生成，不再手抄三份。
- **不回填存量**：老日志/老用量/老兑换记录的身份列留空（NULL/空串），语义是「当时没记」。
  `quota_data` 的存量行在这两列上是 NULL、新行是空串，所以 upsert 判据对这两列用
  `COALESCE(col, '') = ?` 比较（`applyQuotaDataKey`）——直接 `= ''` 匹配不到 NULL，部署后
  首次保存就会给同一聚合键再插一行。NULL 本身不改写，仍是「当时没记」。
- **跨仓库契约（BFF 侧）**：上述列在本分支上线后才存在，且不保证有值；读之前先判空。
  `quota_data` 的存量行仍可能是 NULL，拼接/展示时按「未知」处理。老日志按旧列名（`users`
  反查）展示的旧逻辑不改也不补——两套数据共存时，新行显示快照，老行显示当前值/空。

**已知缺口**：

- 只对新建行生效，存量不回填、不做修复脚本（与渠道秘钥指纹同一形态）。
- **部门改名不会立刻刷新成员缓存**：`UpdateDepartment` 只改 `department` 表，`user:<id>` 里的
  `DepartmentName` 要等缓存过期（`SYNC_FREQUENCY`，默认 60s）才重建，所以这段时间内新产生的
  日志/用量仍写旧名，`quota_data` 会把旧名/新名拆成两行。当前业务不会改名，接口虽仍在
  `PUT /api/department/` 上可达，但没有调用方，故未加「按部门批量刷成员缓存」。若以后要启用
  改名，在改名成功后按 `department_id` 取成员 id 逐个 `PublishUserAuthCache`——不要用
  `invalidateUserCache`：那会连缓存里的 `Quota` 一起丢掉，而批量更新模式下数据库余额还没跟上
  缓存，重建时会读出偏高的余额。

### 八、新建渠道按凭据测试连通性

上游只有 `GET /api/channel/test/:id`，必须先落库拿到 id 才能测。管理端「新建渠道」弹窗在保存前
就要逐模型测连通性，于是加一个 `POST /api/channel/test`：

- `controller/channel_test_fork.go` —— 用请求体里的 `type/base_url/key/model/endpoint_type?/stream?` 内存构造
  `model.Channel`（`Id = 0`），复用现有 `testChannel()`。与 `POST /api/channel/fetch_models`
  同一套「不落库预览」思路。多行秘钥只取第一把（`credentialKeyFor`，与 `fetch_models` 共用同一实现）；
  key 允许为空，因为「自建算力」渠道走内网网关、上游不校验秘钥。`endpoint_type` / `stream` 与
  `GET /test/:id` 同口径透传（新建弹窗要测非 chat 端点或流式）；未知的 `endpoint_type` 落回
  `testChannel()` 默认分支（chat 端点 + OpenAI 格式），与老接口行为一致。
- `controller/channel-test.go` 四处 `// [FORK]` —— `testChannel()` 在两种渠道上都不做定价校验、
  照实记账但恒不计价（见下方「渠道测试的记账口径」），并在调 `RelayErrorHandler` 前把上游响应体里的
  明文凭据（含 Codex 的 OAuth token）替换成 `[REDACTED]`；`TestChannel` 的两个错误分支再对回给前端的
  message 做一次同样的脱敏——这个接口只需要 `ChannelOperate`，上游回显 Key 等于绕开
  `ChannelSensitiveWrite` 读到密钥。
- 错误 message 过 `redactCredentialError`，脱敏集合由 `credentialSecrets()` 给出（秘钥本身 +
  Codex 的 `access_token`/`id_token`/`refresh_token`），多 Key 渠道取上下文里本次实际下发的那把。
  文本规则在 `redactCredentialText()` 里（原文 + QueryEscape + PathEscape 三种形式），
  `redactCredentialError()` 只多一层「没替换到东西时原样返回原 error」——渠道测试要保留
  `*common.Message` 的 `message_key`（前端靠它翻译），上游的 `sanitizeFetchModelsError()`
  （`fetch_models` / 渠道余额）没这个需要，所以还是 `errors.New` 重包。

  **上游那份 `sanitizeFetchModelsError()` 保持原样，fork 不改它**（它所在的
  `controller/channel_upstream_update.go` 是上游高频改动的文件，为了一个无行为变化的
  重构去碰它不值得）。代价是同一套替换规则存在两份等价实现：动了其中一份的语义要同步另一份。
- `router/channel-router.go` 注册 `POST /test`，权限用 `authz.ChannelSensitiveWrite`（与 `POST /fetch_models` 一致）：
  两者都是「带鉴权头打管理员临时输入的 base_url 并回显上游错误」，对只有 `ChannelOperate` 的管理员
  等于一个有回显的内网探测能力。

**已知缺口：依赖渠道 settings 的类型测不到。** 构造出来的临时渠道只有 `type/base_url/key`，
`validateChannel()` 要求它们补齐 settings / `Other`，所以 `TaskPlugin`（缺 `task_plugin_key`）与
`VertexAI`（缺部署区域）在预览态会直接 400。`POST /fetch_models` 用
`applyTaskPluginModelPreview` / `buildAdvancedCustomModelPreviewChannel` 补齐了其中一部分；本接口
**没有**跟着补——保存后走 `GET /api/channel/test/:id` 能测，新建弹窗对这些类型不能测。
需要时再按同样的思路补，别指望它现在能覆盖全部渠道类型。

400 的 message key `type and model are required` 已登记进 7 个前端语言包（与 `Invalid parameters` 同口径）。

`testChannel()` 签名未变，既有两个调用点（`TestChannel` 与 `testChannelForHealthCheck`）零改动。

**渠道测试的记账口径**：预览态、已保存态、定时健康检查现在走同一条路径——照实记账，恒不计价。

- 写 `logs` 与 `quota_data`，`quota` 恒为 0，钱包不动（改造前预览态不写日志，已保存态按网关
  定价写一个**假金额**，定时健康检查每轮都把这个假金额累进 `quota_data`）。
- `prompt_tokens` / `completion_tokens` / `cache_tokens` 照实写；缓存写入写两个 key，
  日志详情读 `cache_creation_tokens`、`quota_data` 读 `cache_write_tokens`。
- `other.billing_exempt = true`，管理端前端（`token-master`）据此把金额列渲染成 `—` 而不是 ￥0；
  本仓库前端不渲染日志，这条标记只对 BFF / 前端生效。
- 不写 `token_name`：测试没有使用任何用户密钥，写死 `Model test` 会让「密钥用途」列凭空多出一种用途。
- 预览态（`Id == 0`）`channel_id` 记 0、`channel_name` 快照留空，日志页渠道列显示 `—`。
- 测试路径上的 `ModelPriceHelper` 已删除：未配价模型会让「连通性测试」因与连通性无关的原因失败，
  查不到价时还会返回写死的 37.5 兜底倍率（`SelfUseModeEnabled`）。
- 历史行不回填：改造前已保存渠道的测试行仍带真实 `quota`，在用量统计里继续显示金额。

### 九、供应关系优先级（`abilities.priority` 参与选路）

**背景**：上游缓存选路只读 `channels.priority`；`abilities.priority` 虽然存在且 `GetChannel`
（缓存关闭时的 DB 路径）会读它，但开着内存缓存时它**不参与任何选路**。而 `abilities` 的主键是
`(group, model, channel_id)`，正好就是「一条供应关系」——同渠道可以给不同模型设不同优先级。

**做法**：让缓存选路改读 `abilities.priority`，缺行时逐渠道回退 `channels.priority`。

- **候选集合不动。** `group2model2channels` 仍由 `channels` 派生，`abilities` 只提供「这条供应关系
  的优先级」。不从 `abilities` 重新派生候选，是为了不引入孤儿行与停用渠道残留。
- **新增查询表** `priorityLookup`（`model/channel_priority_cache_fork.go`）：`(group, model, channel_id)
  → priority`。`InitChannelCache` 在**锁外**构建（构建要遍历全部 abilities 行，放锁内会阻塞所有选路），
  与候选列表在同一次锁内发布，二者来自同一次 DB 读取。
- **nil 语义**：行存在即采用其值，`NULL` 视作 `0`（对齐 `GetChannel`）；行不存在才回退
  `channels.priority`。所以「删掉某渠道的 abilities 行」不会把它排除出选路，只是把优先级降回渠道级。
- **写接口** `PUT /api/channel/ability/priority`（body `{model, channel_id, priority, group?}`）：
  只改一条 `(group, model, channel)` 的 abilities 行，不写 `channels` 行。`priority` 限 1–999；
  `group` 缺省为 `default`；目标行不存在返回 404。写后立即 `InitChannelCache()`，不等 3 秒 sync。
- **与 `ReorderChannelPriority` 的区别**：`POST /api/channel/priority/reorder` 是渠道级**全量重排**——
  改 `channels.priority`，并把该渠道**所有** abilities 行一起改成新值，用于调整渠道之间的整体顺序；
  `PUT /api/channel/ability/priority` 是**单条**设置，只动一个模型 × 一个渠道。想只调某个模型的优先级
  就只能用后者，用重排会把同渠道其它模型一起改掉。两者语义不同，都保留。
- **`UpdateAbilities` 保留单条 priority**（`model/ability.go`）。它原本先 `DELETE` 该渠道全部
  abilities 行再按 `channel.Priority` 重建，管理员设好的单条优先级会被「改渠道名 / 权重 / 模型列表
  / 批量打标签 / 上游模型同步」任一动作清零。现在 `DELETE` 前记下现有 priority，重建时还原，
  `enabled` / `weight` / `tag` 仍按当前渠道状态重建——它们本来就该跟着渠道走。模型列表里删掉的
  模型不会残留，重建后该行消失，维持原语义。两条还原规则：
  - **同一条供应关系按 `group|model` 还原**；
  - **`group` 变化（`default` → `vip`）时 `group|model` 键失配，保留键退化为 `model`**：同名的行
    沿用该 model 的 priority，多个旧 group 取值不同时取较大者（结果确定，且不压低已有优先级）。
    不用「新旧 group 有无交集」做条件：本产品只建单 group 渠道，一换组必然无交集，那等于换个
    说法保留静默丢失。代价是换到 priority 量级不同的 group 时旧值会被带过去，要回渠道级值用
    `PUT /api/channel/ability/priority` 单条改，或跑 `FixAbility` 重建。
- **改渠道级 priority 真的改道**，不再「返回 200 而选路不变」。保留不能是无条件的，否则
  `Channel.Update()`（`PUT /api/channel/` 带 `priority`，内置控制台的优先级 spinner / 编辑抽屉，
  `web/` 随二进制发布、可达）与 `EditChannelByTag`（带 `priority` / `models` / `group` 任一，
  三者都走重建；只有 `tag` / `weight` 才发整表 `UPDATE`）就只是改了 `channels.priority`、
  不影响选路。做法是最小侵入：`Channel` 上加非持久化的
  `PreviousPriority *int64`（`gorm:"-"`），两个调用方在写 `channels` 行**之前**把旧值填进去
  （tag 编辑按 id 逐条读，因为一条 tag 下有多个渠道、各自的旧值不同），`UpdateAbilities` 里
  priority 等于旧值的行算「沿袭渠道级」、按新 `channel.Priority` 重算，其余行算「单条覆盖」、
  原样保留。没填（nil，其余调用点）表示调用方没动渠道级 priority，一切沿用。四条回归测试都在
  `model/channel_priority_cache_fork_test.go`：`TestChannelUpdateAppliesChannelPriorityToInheritedRows`、
  `TestEditChannelByTagAppliesChannelPriorityToInheritedRows`、
  `TestEditChannelByTagPriorityOnlyKeepsOverrides`、`TestChannelGroupChangeKeepsPerModelPriority`。
  - **tag 编辑只带 `priority` 也走重建**（`shouldReCreateAbilities`）：否则 `UpdateAbilityByTag`
    一句 `UPDATE abilities SET priority` 会把这个 tag 下所有单条覆盖一起改掉（同一接口多带一个
    `models` 字段结果相反），且不走 `UpdateAbilities` 的「channel 行 → abilities 行」锁协议，与
    并发重建交错时写入会被删除/覆盖。代价是 tag 下渠道全部重建一次（`DELETE` + `INSERT`）。
  - 已知边界：**单条覆盖恰好等于渠道级值的行无法与「沿袭值」区分**，按沿袭处理——下次改渠道级
    priority 时会被一起带走。要保住这种行，就把渠道级 priority 改成别的值，或改用单条接口。
- **重建与单条优先级写入互斥**。`UpdateAbilities` 是「读旧 priority → 删 → 插」的读改写，
  `UpdateAbilityPriority` 是单条 `UPDATE`：不加锁时重建会用读到的旧值覆盖并发的写入（接口返回 200、
  优先级静默丢失），或在行被删掉的那一瞬间让写入影响 0 行、误报 404。现在两条路径都在事务里先
  `SELECT ... FOR UPDATE` 渠道行，锁序与 `AddAbility` / `DeleteAbility` 统一为「channel 行 → abilities 行」。
  SQLite 不支持该语法（`lockForUpdate` 跳过），靠它的单写者模型兜底。
- **`FixAbility`（`POST /api/channel/fix`）不保留逐条 priority。** 它与 `UpdateAbilities` 相反：
  `TRUNCATE` 后按 `channels` 用 `AddAbilities` 重建，每行 priority 取 `channels.priority`（渠道无该值时
  落 0），所以单独设过的逐条优先级会被重置，而它只存在 `abilities` 这一处、重置后无法恢复，选路
  结果随之整体改变且没有提示。这是既定边界而非待修，前提是本产品**不使用**自带控制台的「修复渠道
  一致性」按钮，BFF 也不调用该接口；仓库内唯一的自动调用是 `main.go` 启动时 `InitChannelCache`
  panic 后的一次重试（`main.go:98`），那种情况本来就要重建表与缓存。`FixAbility` 的语义是「以
  `channels` 为权威的兜底修复」，保留逐条覆盖会让「修复」不再修复被改坏的渠道级值，所以没有像
  `UpdateAbilities` 那样加 `[FORK]` 保留逻辑。若将来真要使用该入口，按「清空前快照
  `(group, model, channel_id) → priority`，重建后逐条回写」或「清空后对现存渠道改调 `UpdateAbilities`，
  只把 `AddAbilities` 用于真正的新渠道」补齐即可。

**增删单条供应关系**（`POST|DELETE /api/channel/ability`，`model/channel_ability_fork.go` 与
`controller/channel_ability_fork.go`）：

- **`channels.models` 是权威，`abilities` 是重建产物。** 直接插一行 abilities 会在两处失效：
  缓存选路的候选列表由 `channels` 派生（不读 abilities），请求根本看不到这一行；任何一次
  `UpdateAbilities` 又会先删光该渠道的 abilities 行再按 `channels.models` 重建，这一行随即消失。
  所以两个接口都以渠道的 `models` 列为写入点：新增时把模型名写进去（给了 `upstream_model`
  就同时写 `model_mapping`），然后调用 `UpdateAbilities` 重建；删除时分两路——别名（`model_mapping`
  里有该键且目标 ≠ 键）摘掉模型名并清掉映射、重建 abilities，**原生同名只写停供清单、`models`
  不动**（见「二十五」）。
- **行锁**：读写 `models` 列是读改写，两个并发新增不加锁会丢一条。两条路径都先
  `lockForUpdate` 锁住渠道行，并在锁内完成去重、写列与重建。
- **group 用渠道原始 token**：`UpdateAbilities` 按 `channels.group` 的原始 token 写 group 列
  （不 trim），所以校验与回写都用原始 token，否则刚重建出来的行查不到。`PUT
  /api/channel/ability/priority` 的 group/model 也走同一个 `resolveAbilityRelation`，三个
  写接口对同一个逻辑关系用同一套口径。
- **关系是否存在只看 `channels.models`**：`abilities` 行可能正处在「已删、`models` 未改」的
  重建中间态。新增按 `models` 判重（孤儿 abilities 行不挡幂等处理），删除也按 `models` 判存在
  （行缺失时仍写停供或摘模型），所以 DELETE 不会对一条仍在选路的关系回 404。
- **重复新增是幂等 200，不是 400**：前端靠 200 走完 `applyWriteDone` + reset，否则那条「新增行」
  永远清不掉。幂等分支顺手清掉停供标记，但**不覆盖库里已有的 priority**（请求值来自界面默认 1）；
  只有库里 priority 从未设置过（`0` / `NULL`）时才按请求值落库。abilities 行缺失、由本次
  `UpdateAbilities` 补建出来的行也按「从未设置过」处理——它的值只是 `channels.priority` 的拷贝，
  渠道级值非 0 时若当成已有值保留，请求里的 priority 会被静默忽略、接口回显与请求不一致。
- **响应回显库里实际生效的值**（`model.AbilityBinding`）：幂等分支不写 priority、`upstream_model`
  缺省时也不动 `model_mapping`，所以 `priority` 取该 abilities 行的真实值（库里是 3 时再传 999 仍
  回 3），`upstream_model` 取「映射目标，否则直连同名」。照抄请求值会让调用方把界面显示成 999、
  或以为别名已经改成了空。
- **已知边界：单条增删只对单 group 渠道语义正确，多 group 渠道会连带影响其它 group。**
  `channels.models` 是渠道级而不是 group 级的列，`abilities` 又按它重建，所以两处都不是 group 级：
  - 新增（`POST /api/channel/ability`）：请求 `group=vip` 时模型名照样写进 `channels.models`，
    重建会给该渠道**每个 group** 各插一行。请求里那条（`vip`）的 priority 用 body 传入值，其它
    group（如 `default`）的新行取 `channels.priority`——原本不服务该模型的 `default` 也可能开始
    被选路。
  - 删除（`DELETE /api/channel/ability`）：别名摘掉模型名后，其它 group 下的同名行一起消失——与
    「在渠道接入改模型清单」的行为一致；原生同名两处都不动，只写停供清单。

  两条路径的响应都只回请求里那一行，不返回实际受影响的 group，调用方无法从结果判断影响范围。
  **本产品只建单 group 渠道**（BFF 也固定写 `default`，见本节末的已知边界），所以不为此改成
  group 级模型清单，也不在接口里拒绝多 group 渠道。若将来允许建多 group 渠道，必须二选一：改成
  group 级模型清单，或在这两个接口里显式拒绝 group 数 > 1 的渠道（400），并补一条 `default,vip` 渠道的回归测试，断言只影响请求的 group。

**已知边界**：BFF 的写接口固定落 `default` 组；查询表本身不做 group 过滤，但部署里若存在多 group
渠道，单条优先级目前只对 `default` 组生效。

### 十、模型标签筛选（`c20679b0c` + `7a45e2f54`）

**背景**：模型列表页要从「标签」筛模型。上游 `/api/models/search` 只有一个 `keyword`，它把
`model_name` / `description` / `tags` 三列 OR 起来模糊匹配——按标签筛会连模型名、描述里
碰巧出现该词的行一起返回。

**做法**：

- **搜索加一格 `tag`**（`model/model_meta.go` 的 `SearchModels` / `SearchModelsWithChannels`、
  `controller/model_meta.go`）：只匹配 `tags` 一列，**子串匹配**，与 keyword 对 tags 的口径一致
  （取舍见「已知限制」）。`GET /api/models/`（`GetAllModelsMeta`）不带这个筛选，恒传空串。
- **合成行（`id=0`，「渠道里有、还没建元数据」）的两个口径**：带 `tag` 时不追加（合成行没有
  tags）；`status=disabled`（列表页的「未上架」）时**追加**——合成行的 `status` 零值就是 0，
  上游原本只在完全不带筛选时才追加，导致「未上架」这一页整批为空，而这正是该页最主要的
  操作对象。

**已知边界**：`tag` 是子串匹配，不做逗号边界匹配。大小写不敏感（`LOWER(tags) LIKE ?`，
与标签字典接口同一口径）。

**文件**：`model/model_meta.go`、`controller/model_meta.go`（上游文件，`[FORK]` 标记）、
`controller/model_management_test.go`（`tag_filtering` 与 `status=disabled` 用例）。

### 十一、模型标签字典接口（`7cd06ea44`）

**背景**：列表页改成服务端分页后，筛选框的标签候选只能从当页 20 条模型的 `tags` 里现算。
命中超过 20 条时，只在第 21 条之后出现的标签就看不到建议了（手打仍能筛到，只是没提示）。

**做法**（`GET /api/models/tags?keyword=&limit=`，`model/model_tag_fork.go` +
`controller/model_tag_fork.go`）：`models.tags` 是 `varchar(255)` 逗号串，没有独立标签表，
所以把列拉回来在内存里拆：按小写去重（按 `id` 序保留首次出现的原样大小写，因此哪种拼写
可复现）、`sort.Strings`（码点序，不是拼音序）、默认上限 50 条。带 `keyword` 时先让 DB 按子串
粗筛整格，再在内存按「单个标签含该词」收窄——否则 `vision,旗舰` 这种整格命中会让不相关的
标签冒出来。权限 `model:read`。

**大小写口径**：`SearchModels` 的 tag 筛选与这里的粗筛都用 `LOWER(tags) LIKE ?`（传入值
`ToLower`），所以 PG 上也大小写不敏感。字典按小写去重只留一种拼写，而筛选不区分大小写，
同一标签同时存在 `Vision` / `vision` 时点选任一拼写都能筛到全部变体。手打大小写和库里不一致
同样能拿到候选。

**文件**：`model/model_tag_fork.go`、`controller/model_tag_fork.go`、
`controller/model_tag_fork_test.go`（含 SQLite/MySQL/PG 三库用例，后两库需 `TEST_MYSQL_DSN` /
`TEST_POSTGRES_DSN`）；路由注册在 `router/api-router.go` 与
`middleware/access_token_routes.go`（两处都是单行 `[FORK]`）。

### 十二、失败调用的调用状态落库（`fork/feat/log-call-status-on-main`）

**背景**：上游 usage log 只覆盖走到计费的成功调用。以下失败此前在控制台完全看不到：中间件前置
校验/鉴权拒绝（模型未上架、无可用渠道、密钥无权限、密钥不可用、渠道被禁）、`controller/relay.go`
的本地请求校验失败、以及预扣费/额度不足——后者显式带 `ErrOptionWithNoRecordErrorLog`，被
`RecordRelayErrorLog` 主动跳过。另有一类虽落库但 `error_code` 无诊断价值：无可用渠道统一记
`model_not_found`，上游 401/429 只记 `bad_response_status_code`，无法区分「模型未上架」与
「有模型但没渠道」，也无法区分「用户密钥不可用」与「上游限速」。

**做法**：

- **中间件落库**（`middleware/utils.go`）：`abortWithOpenAiMessage` 末尾补记一条错误日志。只覆盖
  「已认证用户、可归类的客户端失败」——`userId == 0`（未认证）与 429（本地模型限流，
  `middleware/model-rate-limit.go`）不写，避免日志放大；调用方未给码时按状态码推导
  （401→`invalid_token`、403→`access_denied`、其余 4xx→`invalid_request`），推导不出用户可见
  状态的 5xx 也不写（带显式码的 5xx，如模型未上架，仍写）。先 `RecordRequestPolicyTermination`
  再 `RecordRelayErrorLog`，否则落库内容缺这次失败对应的策略决策。
- **日志 content 固定英文**（`middleware/utils.go`）：错误日志的 `content` 必须与读者语言无关，
  否则同一次失败在不同语言的请求里落下不同文本，检索与聚合都对不上。为此把
  `abortWithOpenAiMessage` 拆成 `abortWithLogMessage(c, status, message, logMessage, code...)`
  分发层，并新增 `abortWithI18nMessage(c, status, key, params, code...)`：响应用
  `i18n.T(c, key, params)` 保持读者语言，落库用 `i18n.Translate(i18n.LangEn, key, params)` 取同一
  key 的英文句子。`middleware/distributor.go` / `auth.go` / `task_plugin.go` 共 17 处本地化调用点
  迁到 `abortWithI18nMessage`；本来就是英文句子的调用点（`abortWithOpenAiMessage`）行为不变；
  429 那 4 处不落库，有意不迁移。
- **非中间件的失败补记**（`controller/relay.go`）：本地请求校验失败补一条 `RecordRelayErrorLog`；
  `PrepareRequestBilling` 失败走新增的 `ForceRecordRelayErrorLog`（与 `RecordRelayErrorLog` 同在
  `service/relay_error.go`），它清除 `ErrOptionWithNoRecordErrorLog` 抑制标记后落库，保留
  `error_type` / `error_code` / `status_code` 等全部信息（仍受 `constant.ErrorLogEnabled` 开关控制）。
  额度类失败（`insufficient_user_quota` / `pre_consume_token_quota_failed`）的文案是 billing 层按
  读者语言生成的，落库前换成固定英文句子（`Insufficient user quota` /
  `Not enough quota to pre-consume for this request`）；只换落库副本的文案，原错误对象不变、
  响应仍是读者语言，与上面「日志 content 固定英文」同一口径。
- **定价失败落库文案**（`relay/helper/price.go` / `relaykit/types/error.go`）：`model_price_error` 的
  文案由 `i18n.T(c, ...)` 按读者语言生成（`relay.model_price_not_configured`（含 admin 变体）/
  `relay.task_usage_price_unsupported` / `relay.shared_task_price_needs_override`）。生成处用新增的
  `types.ErrOptionWithLogMessage(i18n.Translate(i18n.LangEn, key, params))` 把同一 key 的英文句子
  作为「落库专用文案」带上（`NewAPIError.logMessage` / `GetLogMessage`；`types.NewError` 包装时经
  `errors.As` 保留），`RecordRelayErrorLog` 落库前优先用它写 `content`——额度类走
  `ForceRecordRelayErrorLog` 的按码替换，两条路径都不改响应文案，理由同上。
- **错误码归一**（`relaykit/types/error.go`）：删 `ErrorCodeModelNotFound`，新增
  `model_not_listed` / `no_available_channel` / `get_channel_failed`（渠道选择路径一分为三）与
  `invalid_token` / `upstream_unauthorized` / `upstream_rate_limited`（状态码专属码）；新增
  `GetUpstreamErrorCode` / `SetErrorCode` / `SetRecordErrorLog` 三个方法。
- **渠道选择定码**（`service/channel_select.go`）：`modelFailureCode` 在错误路径上判定模型是否
  **显式下架**（`model.IsModelRetired`）：下架→`model_not_listed`，其余（已上架，**或目录里
  压根没有该行**的模型）→`no_available_channel`；取渠道本身出错→`get_channel_failed`。目录
  查询失败**不**臆断「未上架」（那是把数据库故障当成用户配置问题），改记 `common.SysError`
  并退回 `no_available_channel`。
- **上游 401/429 定码**（`service/error.go`）：`RelayErrorHandler` 拆出 `relayErrorHandlerRaw`，
  在结果上按上游状态码覆盖 `error_code`（401→`upstream_unauthorized`、429→
  `upstream_rate_limited`），**不改 `StatusCode`**；新码不带 `channel:` 前缀，`IsChannelError`
  判假，管理员配置的按状态码重试/禁用策略照常生效。
- **保留上游具体原因**（`service/relay_error.go`）：覆盖码会丢掉 provider 的具体原因
  （`invalid_api_key` / `insufficient_quota`），故在 `other.admin_info.upstream_error_code` 另存
  一份，仅当上游码非空且不同于归一码时写。
- **模型目录优先级**（`model/model_meta.go`）：新增 `IsModelListed`，复用 `resolveModelMetadata`
  的目录优先级（exact → prefix → suffix → contains），只认启用行；`resolveModelMetadata` 补
  `Order("id")` 作 tie-break，同规则多行命中时结果稳定。
- **错误日志带模型名**（`middleware/distributor.go`）：`original_model` 原本只在成功选路后写入，
  提前到选路前写，让其后的前置校验失败日志也带得上模型名（成功路径稍后用同值覆盖，无副作用）。

**对外契约变更声明（重要）**：「无可用渠道」失败此前是 HTTP **503** + `code: "model_not_found"`，
现在**状态码仍是 503**，`code` 拆成三个：`model_not_listed`（模型**显式下架**）、
`no_available_channel`（**其余一切无可用渠道**：已上架但无可用渠道，或目录里没有该行的模型）、
`get_channel_failed`（取渠道报错）——三条失败路径在 `service/channel_select.go` 都返回
`http.StatusServiceUnavailable`。**依赖旧 `model_not_found` 的调用方需同步**。401/429 的
**响应码不是**变更——`ToOpenAIError()` 对 `ErrorTypeOpenAIError` 分支返回原始上游 RelayError，
客户端仍收到上游自己的码；归一码只写进 usage log 的 `error_code`。

> **错误码归类修正（2026-11-28）**：`modelFailureCode` 初版按「是否已上架」（`model.IsModelListed`）
> 定码，把「目录里没有该行的模型」也判成 `model_not_listed`。这与
> `model/model_listing_cache_fork.go` 写明的不变量（无目录记录 ≠ 下架）以及 `Distribute` 里
> 「只拦显式下架」的前置拦截相矛盾：**上游渠道被停用**、目录又没有该行的模型（有渠道行、无
> 目录行）被误报成「模型未上架」。现改为只按「显式下架」（`model.IsModelRetired`）判定，无目录
> 记录一律归 `no_available_channel`。这是**对外契约的语义变更**：`model_not_listed` 的取值集合
> 收窄为「显式下架」，调用方若以 `model_not_listed` 判断「模型未上架」，将不再命中从未建档的
> 模型，需知悉。

**残留 `model_not_found` 字面量（确认无需清理）**：`types.ErrorCodeModelNotFound` 常量已删、全仓
无引用（`grep -rn "ErrorCodeModelNotFound" --include="*.go" .` 零命中）；字符串字面量仍存两处，
都在本分支未改动的文件、属不同路径：

- `controller/model.go` 的 `RetrieveModel`（`GET /v1/models/:model`，OpenAI 兼容接口）返回
  `"model_not_found"`——是 OpenAI 契约字面量，与错误码归一无关，保留；
- `pkg/perf_metrics/outcome.go` 的 `classifyFailure` 把它当**上游码**归类，与新码一样落
  `OutcomeFailure`，无回归。

**控制台展示（已知限制）**：错误日志的 `content` 是已渲染的英文句子（`model` / `group` 参数已代入）。
前端用量日志对错误日志走 `renderLogContent(other, t) ?? log.content` 回退，而错误日志路径
（`model.RecordErrorLog`）不写 `content_parts`、前端也不按 `error_code` 本地化，因此控制台展示的
是英文原文。本 fork 不改前端，接受这一口径：日志是运维产物，固定英文句子利于跨语言检索。

**`[FORK]` 标记**：本分支最初直接改上游方法体、未加标记，与其余十一组定制的约定不符；
已按「每处独立改动点一条」补齐——在 8 个上游文件里新增 17 处 `// [FORK]`，全仓计数由 191
升到 213。只标改动块、不给整个函数加标记，与既有 191 处同口径；像「响应文案随读者语言、
落库固定英文」这类在每个调用点都成立的约定，只在定义处（`middleware/utils.go`、
`service/channel_select.go`）标一次，不逐调用点重复；测试文件不加标记（改动靠跑用例保证）。

**文件**：`middleware/utils.go`、`middleware/distributor.go`、`middleware/auth.go`、
`middleware/task_plugin.go`、`controller/relay.go`、`model/model_meta.go`、
`relaykit/types/error.go`、`service/channel_select.go`、`service/error.go`、
`service/relay_error.go`；测试
`middleware/utils_fork_test.go`（新增）、`middleware/distributor_test.go`、
`controller/relay_error_log_test.go`、`service/error_test.go`、`model/model_meta_fork_test.go`（新增）、
`router/relay_router_test.go`。

**三库实跑记录**（2026-11-26）：

- 环境：Go `go1.26.11 darwin/arm64`；SQLite（测试用 `:memory:` 内存库）；MySQL `8.0.46`
  （`mysql:8.0`，`127.0.0.1:13306`）；PostgreSQL `16.15`（`postgres:16-alpine`，
  `127.0.0.1:15432`）。
- 命令：

  ```bash
  TEST_MYSQL_DSN='root:testpass@tcp(127.0.0.1:13306)/newapi_cr_test?charset=utf8mb4&parseTime=True&loc=Local' \
  TEST_POSTGRES_DSN='postgres://tm:tm_dev_password@127.0.0.1:15432/newapi_cr_test?sslmode=disable' \
  go test ./middleware/ ./service/ ./model/ ./controller/ ./router/ -count=1
  ```

- 结果：`middleware`、`service`、`router` 全 PASS；`model`、`controller` 的 **MySQL 子测试**
  FAIL，SQLite 与 PostgreSQL 子测试全 PASS。定稿修复（`abortWithLogMessage` 分发层、
  `ForceRecordRelayErrorLog` 归位 `service/relay_error.go`、`IsModelListed` 的 `Order("id")`）
  后在同一工作树复跑，逐包结果与 MySQL 失败点与上表完全一致；`go build ./...` 与
  `relaykit` / `tokenkit` 的 `GOWORK=off go build ./...` 均通过。
- MySQL 失败是**既有限制、与本分支无关**：共 12 处（`model` 1 处 + `controller` 11 处），报错一致为
  `Error 1170 (42000): BLOB/TEXT column 'phone' used in key specification without a key length`，
  源自 `model/user.go` 的 `Phone *string ... uniqueIndex:uk_users_phone`——MySQL 把 `*string` 渲染成
  `TEXT`，唯一索引需要 key length（PG / SQLite 无此约束）。该 tag 在**那次记录时**（2026-11-26）未改动，
  并在 `fork/main` 的干净 worktree 上以同一 DSN 复现同一报错
  （`go test ./model/ -run TestAuthCacheIntegrityDatabaseMatrix`：`/mysql` FAIL，
  `/sqlite`、`/postgres` PASS）。与上面「数据库」一节的「MySQL 不在运行范围」一致。
  > **更新（2026-12-09，`feat/phone-no-unique`）**：该 `uniqueIndex` 已随「手机号不再唯一」删除，
  > 上述 1170 的直接成因消失。但 MySQL 未重跑：既有失败点 12 处是整包 `model` / `controller` 的
  > MySQL 子测试，是否还有别的 1170 来源（其它 `*string` + 索引的组合）未逐一核对，
  > 因此「MySQL 不在运行范围」的结论不变。
- `relaykit` / `tokenkit` 独立构建：各自 `GOWORK=off go build ./...` 通过。

### 十三、自动停用只放行秘钥类 `channel:*` 错误

**上游行为**：`ShouldDisableChannel` 里 `if types.IsChannelError(err) { return true }` 一刀切——
所有 `channel:` 前缀的错误都无条件停用渠道，连状态码、关键词、`skipRetry` 都不看。

**问题**：这一个分支混了两类性质完全不同的错误：

| 错误码 | 真实含义 | 停用后能否自愈 |
|---|---|---|
| `channel:invalid_key` | 秘钥失效 | 换钥即可 |
| `channel:no_available_key` | 所有秘钥都已停用 | 补钥 / 启用即可 |
| `channel:param_override_invalid` | 渠道「参数覆盖」表达式写错 | **不能**，得人改配置 |
| `channel:header_override_invalid` | 自定义 header 配置错 | **不能** |
| `channel:model_mapped_error` | 模型映射配置错 | **不能** |
| `channel:aws_client_error` | AWS 适配器内部错误 | **不能** |
| `channel:response_time_exceeded` | 批量测试超时 | **不能**（但这个码不经过 `ShouldDisableChannel`，见下） |

其中后四个与「秘钥是否失效」无关，却同样会把渠道停掉，而且停掉不会自愈。

**需求**：产品口径是「只有秘钥类原因可以自动停用」，所以只放行前两个。

**做法**（`service/channel.go`，`// [FORK]` 标记）：把 `IsChannelError` 分支的值从 `true`
改成 `isKeyRelatedChannelError(err)`，该函数只对 `channel:invalid_key` 与
`channel:no_available_key` 返回真。**这一分支直接给出结论，配置类错误不会再往下走**——
若让它 fall-through 到状态码 / 关键词判据，`param_override` 的 `return_error` 只要把
`status_code` 写成 401、或文案里带上额度类词汇，就会绕过白名单重新被停用。
请求本身仍然带着上游原文失败，只是渠道不进停用状态，错误不会被吞掉。

**测试**：`service/channel_disable_fork_test.go`（新增文件按 fork 约定带 `_fork_test` 后缀）。
覆盖四组：秘钥两类仍停用、配置五类不再停用、**不带 `skipRetry` 的配置类错误在 401 状态码与
额度类文案下也不停用**（这条是 fall-through 的回归守卫，实测把它改回 fall-through 会变红）、
以及 401 / 429 / 关键词 / nil / 总开关关闭这些非 `channel:*` 路径的行为不变。

**`response_time_exceeded` 与这份白名单无关**：该错误码只由 `controller/channel-test.go` 的
`testChannelForHealthCheck` 构造，而那里是在 `ShouldDisableChannel` 调用**之后**才把
`shouldBanChannel` 直接置 `true`（超时判据独立于错误码判据）。所以它在不在白名单里都不影响
超时停用，`ChannelDisableThreshold` 配成什么都不改变本节结论，也不需要「恢复超时判据时加回
白名单」。

**代价（有意接受）**：配置类渠道不再被停用，等于**失去了上游那次「一刀切停用」附带的隔离**。
`service/relay_error.go` 的 `DecideRelayRetry` 仍把 `channel:*` 一律视为可重试，于是配置错的
渠道会留在选路池里：每个路由到它的请求都失败一次再重试到别处，只在错误日志里可见，没有停用、
通知或失败计数兜底。这是「渠道不能因为配置错误被停掉」这条口径的代价，发现途径是错误日志监控。
若要补兜底，方向是在 `ProcessChannelError` 里对配置类错误走审计 / 通知，而不是退回停用。

**两个留在白名单里的「非秘钥」来源（有意，不改错误码）**：
`relay/channel/volcengine/tts.go` 的 ApiKey 格式解析失败、
`relay/channel/providerplugin/adaptor.go` 的「凭据属于别的插件」，两者都打
`channel:invalid_key`。它们同样是「不换凭据就永久不可用」，停用正是想要的隔离，所以维持现状。

**AWS 渠道换钥失效不会自动停用（既有行为，非本节引入）**：`channel:aws_client_error` 只在
`newAwsClient`（密钥段数 / 格式）失败时产生；AWS 凭据真正的过期或签名错误发生在 invoke 期，
走状态码判据，而 403 不在默认停用码段内。排障时不要把它当成本节的 bug。

### 十四、模型下架前置拦截与目录内存快照（`fork/feat/log-call-status-on-main`）

「十二」把「模型未上架」写进了失败调用日志，但只在选渠道失败后才归类：一个已下架却仍挂着可用
渠道的模型，请求依旧会成功。本次把下架判定**前移到选渠道之前**，并把目录判定搬进内存快照，
去掉热路径上的库查询。

- **选渠道前置拦截**：`Distribute` 在 `!pinned && shouldSelectChannel` 分支里，命中「上下架目录里
  命中行且 `status != 1`」即返回 `503` + `model_not_listed`。只拦**显式下架**——目录里查不到该模型
  的行（含渠道里已有、还没建元数据的合成行）不算下架，照旧放行；内部任务 / 插件钉渠道的请求
  （`pinned`）天然豁免。
- **内存快照**：`model/model_listing_cache_fork.go` 在启动与每次 `SyncTopicModels` 同步时重建快照
  （按规则类型分桶：一个 `exact` 映射 + 前缀/后缀/包含三组有序切片；`listed` / `retired` 由同一份
  status 源派生），`Distribute` 与 `modelFailureCode` 都改走 `IsModelRetiredCached`（只拦显式
  下架）；快照未就绪时回退到「十二」的库查询实现，行为不变。
- **启动预热失败会重试**：启动预热失败时用 `service.SyncTopicLoadFailed(model.SyncTopicModels, err)`
  把该 topic 标记为未加载（与 `main.go` 对 OAuth 的处理一致），首个 node-sync tick 会重跑
  `InitModelListingCache`；重试成功前每个推理请求走库回退，快照不会被永久钉死在未就绪状态。
- **判定与归类同源**：库查询侧把 `IsModelRetired` 与 `IsModelListed` 收敛到同一个 resolver
  （`resolvedCatalogStatus`，位于 `model/model_meta.go`），两者只在末端谓词（`status == 1` /
  `status != 1`）上不同，避免查询与优先级各写一份而随时间漂移。
- **对外契约变更声明**：此前「下架」只影响模型广场展示，不拦调用；一个 `status != 1` 但仍有可用
  渠道的模型过去能调用成功，现在一律 `503 model_not_listed`。这是有意的路由层收紧，使用方需知悉。
- **错误码归类修正**：`modelFailureCode` 与前置拦截同源改为只按「显式下架」判定后，「目录里没有
  该行的模型」不再被误记成 `model_not_listed`，而是 `no_available_channel`；详见「十二」的
  `model_not_listed` 语义修正声明。

改动：root `main.go`（启动预热 + `SyncTopicModels` 回调重建）、`middleware/distributor.go`
（前置拦截块，`[FORK]` 共 4 处；目录查询失败放行并打日志）、`service/channel_select.go`
（`modelFailureCode` 改走缓存）、`model/model_meta.go`（`IsModelListed` 与新增的 `IsModelRetired`
收敛到 `resolvedCatalogStatus`）、`router/relay_router_test.go`（回归用例），后端 `i18n/keys.go` 与
`i18n/locales/{en,zh-CN,zh-TW}.yaml`（新增 `distributor.model_not_listed` 文案键，配套「十二」引入的
`abortWithI18nMessage`）；新增 `model/model_listing_cache_fork.go` 与
`model/model_listing_cache_fork_test.go`（与 `model/model_meta_fork_test.go` 共用 dialect harness
与 fixture，不重复）。

> 本增量已随 `c65564832` 提交，已并入下面 `git diff 6ef123cd5..HEAD` 的统计。

### 十五、兑换码精确筛选（`feat/redemption-code-filter`）

**上游行为**：`GET /api/redemption/search` 只有 `keyword` 与 `status` 两个筛选参数。
`keyword` 在 `model.SearchRedemptions` 里走 `id = ?`（输入能转整数时）或 `name LIKE 'xxx%'`
（外加 `id = ?` 的 OR），**完全不碰 `redemptions.key`**。运营手里拿着一张完整兑换码时，
无法在发券列表里定位到那一行；把码填进 `keyword` 只会得到空页（除非某个 `name` 恰好以
这串字符开头）。

**需求**：运营发券页增加独立的「兑换码」输入框，输入完整码精确定位一张券，且能与名称模糊、
状态筛选叠加（不是二选一）。

**做法**：`controller/redemption.go` 读 `code`，作为第三个参数传进
`model.SearchRedemptions(keyword, status, code, startIdx, num)`；model 在 `keyword` 与
`status` 之间插一条 `query.Where("key = ?", code)`：

- **只做 `=`、不做 LIKE**：`key` 是 32 位小写十六进制随机串且有唯一索引，前缀模糊会把相似码
  一起捞回来，那不是精确搜索；
- **服务端归一**：`strings.ToLower(strings.TrimSpace(code))` 去首尾空格、转小写，脚本直连
  `/api` 时复制粘贴带空格、手写带大写也能命中；Web 侧 `normalizeRedemptionCode` 同口径；
- **三个条件取交集**：`code` 不与 `keyword` / `status` 互斥，同时给时结果必须都满足；
  `total` 与 `items` 共用同一条带 WHERE 的 query，分页不会把 total 算成全集。

**为什么必须一路改到 model**：上游对不认识的查询参数是**静默忽略**的（不报 400、不报错）。
只在 controller 读 `c.Query("code")` 却没进 WHERE，前端会拿到 HTTP 200 + 完整一页，
表现成「筛了没筛」。这类静默失效 BFF 察觉不到，只能靠上游 WHERE 与端到端用例锁住。

**改动**：`controller/redemption.go`（读参数、改调用签名）、`model/redemption.go`
（`WHERE <commonKeyCol> = ?` + 归一 + 签名）、`model/redemption_test.go`（7 例：完整码命中、
大小写/空格归一、前缀不模糊、未知码空页、与 `status` / `keyword` 的交集）；新增
`controller/redemption_code_fork_test.go`（用 `httptest.NewServer` 起真实本地 HTTP 服务、
`http.Get` 发真请求，断言 `total=1` 且返回行的 `key` / `name` 与输入一致，7 例）。
用例走 `model.InitDB()` 而不是直接替换 `model.DB`：`key` 是保留字列，WHERE 用
`commonKeyCol`（`initCol()` 在 `InitDB` 里赋值），绕过去会拼出空列名。

**验证**：

```bash
GOPROXY=https://goproxy.cn,direct go test ./model -run '^TestSearchRedemptionsFiltersAndPaginates$' -count=1 -v
GOPROXY=https://goproxy.cn,direct go test ./controller -run '^TestSearchRedemptionsByExactCodeHTTP$' -count=1 -v
```

**部署**：不建表、不改 AutoMigrate，**但必须重新构建并替换网关镜像**。旧镜像不认识
`code`，前端照样 200 + 整页；`token-master/DEVELOPMENT.md` §9 的「跑官方镜像时的表现」
已登记这一条。镜像起来后的人工冒烟：在运营发券页输入列表里的一张完整码应只出一行，
输入任意未知完整码应出空列表。

### 十六、角色权限四档（`feat/role-management`）

**上游行为**：三档角色——`role=1`（成员）、`role=10`（普通管理员）、`role=100`（root /
超级管理员，唯一内置）。多处把「`100` 唯一」写死：root 等值判定用 `== 100`、「最后一个 root」
不变量保护 `100`、`canManageTargetRole` 写成 `myRole == 100 || myRole > targetRole`、内置
admin 角色写死 `100`。

**需求**：扩成四档——`1` 成员 / `10` 普通管理员 / `100` 超级管理员（= 原 root，不迁移）/
`1000` 系统管理员（新增，唯一内置、不可被禁用/删除/编辑）。规则：数值大管数值小；同级互不
可操作（超管之间、普管之间都管不了）；`1000` 与 `100` 功能权限完全一致，唯一差别是 `1000`
能管 `100`。

**做法**：

- `common/constants.go` 新增 `RoleSystemUser = 1000` 并纳入 `IsValidateRole`；内置 admin
  的创建点由 `100` 改 `1000`——实际生效的是首装接口 `controller/setup.go` 的 `PostSetup`。
  `RootUserExists()`（初始化探测）改判为 `role >= 100`：`1000` 与旧内置 `100` 都算「已初始化」。
  不能只认 `1000`——存量库在迁移产出 `1000` 之前会被 `model/main.go` 的 `CheckSetup` 判为未初始化，
  把 `constant.Setup` 置 false，从而重新开放 `/api/setup`（未登录即可调 `PostSetup` 新建管理员）。
  同因，`PostSetup` 增加「库中已有**管理员及以上**用户即拒绝」的兜底守卫（只统计
  `role >= RoleAdminUser`，不算普通成员——首装窗口期 `constant.Setup` 仍为 `false` 时匿名注册
  默认开启，若把普通成员也算「已初始化」，一次抢注就会让守卫永久拒绝 `PostSetup`，而
  `RootUserExists()` 因该用户 `role<100` 仍判未初始化，部署将既初始化不了也注册不出管理员）。
  上游遗留死代码
  `model/main.go` 的 `createRootAccountIfNeed`（全仓已无调用点、且内部写死 `role=100`）
  已**删除**，避免日后被复活时再造一个 `100` 内置账号、破坏「唯一 `1000`」不变量。
  迁移升级内置账号后用 `PublishUserAuthCache` 重发 `user:{id}` 缓存：直接改库绕过了常规
  改角色路径的缓存刷新，而该 key 跨重启存活（不含启动 id、schema 版本未变），不刷新会让
  内置 admin 在 TTL 过期前仍被鉴权当作 `100`，「`1000` 管 `100`」在升级路径上静默失效。
  因此迁移必须在 `common.InitRedisClient()` 之后调用（见本节末），确保 `RDB` 已就绪。
- 所有「root 等值判定」由 `== 100` 放宽为 `>= 100`，让 `100` 与 `1000` 同权：默认 sidebar、
  `calculateUserPermissions`、`updateAdminPermissionsForUserInTx`、`controller/model_meta.go`、
  `service/security_verification.go` 的 `channel:key_read` 与 account delete 门、
  `model/audit_log.go` 白名单、`service/user_notify.go`、`controller/channel-test.go` 取 root
  测试账号。
- 「最后一个 root」不变量的保护对象由 `100` 改 `1000`（`CountEnabledRootUsers` /
  `lockEnabledRootIDsWithTx` / `ensureEnabledRootSurvivesWithTx` / `UpdateWithTx` 预筛 /
  `delete` 守卫），守护唯一内置账号不被降级 / 禁用 / 删除。
- 越级规则收敛到 `canManageTargetRole(myRole, targetRole) = myRole > targetRole`：`1000` 管
  `100/10/1`，`100` 管 `10/1`，`10` 管 `1`，同级（含 `1000×1000`）互不可操作；`CreateUser`
  改为 `user.Role >= myRole`（`1000` 不能再建 `1000`）；`ManageUser` 的 `promote` / `demote` /
  `grant_root` / `revoke_root` 各分支按四档重写；统一编辑（`user_management_fork.go`）与 proof
  绑定（`security_verification_fork.go`）的角色白名单由「仅 1/100」扩成「1/10/100/1000」。
- `model/user_quota_adjustment.go` 的充值越级判定改为 `operatorRole != RoleSystemUser &&
  operatorRole <= user.Role`（`100` 不能再给同级 `100` 充值）。
- 新增 `model/role_migration_fork.go` 的 `MigrateLegacyRootRole`：存量库迁移，调用点在
  `main.go` 的 `InitResources()` 内、`common.InitRedisClient()` **之后**（master-only）。**必须在
  Redis 初始化之后**：迁移会经 `PublishUserAuthCache` 重发 `user:{id}` 缓存，而缓存写入依赖
  `common.RDB` 就绪。此前它被放在 `model.InitDB()`（`InitRedisClient` 之前）执行，此时
  `RedisEnabled` 已为 true 而 `RDB` 仍为 nil，`writeUserCache` 会在 `common.RDB.Eval` 上 nil
  解引用 panic、存量库升级进程直接崩溃；`writeUserCache` 自身也补了 `common.RDB == nil` 守卫
  作为兜底，避免同类调用点再次踩坑。幂等——已存在任何 `1000` 用户即跳过；否则定位内置账号：
  优先 `username='root' AND role=100`，找不到再退化为 `id` 最小、且 `role=100` 的账号（存量库
  旧版允许多 root，可能有多个 `100`，按 `id` 升序取到的是首装时创建的那个）。两条查询都限定
  `status=启用`：升级一个被禁用的账号会让系统里唯一的 `1000` 处于禁用态，而
  `canManageTargetRole(myRole,1000)` 恒为 `false`（要求 `myRole > 1000`），任何角色（含另一个
  `1000`）都无法再通过 API 启用它，只能手工 SQL；宁可挑不出候选、告警指向人工升级，也不静默
  升级一个禁用账号。**`username='root'`
  这条命中条件必须带 `role=100`**：若存在同名 `root` 但角色不是 `100` 的账号（内置账号被改名、
  或普通用户占了 `root`），仍要回退到 `role=100` 的账号，否则迁移会静默失败、系统中永远没有
  `1000`。开头保留 `if !DB.Migrator().HasTable(&User{}) { return nil }` 守卫作为安全网（正常
  调用路径上 `migrateDB()` 的 `AutoMigrate` 已建好 `users` 表）——表不存在即无存量账号可迁移，
  直接 no-op，不报错也不造用户。只升级这一个账号，不做批量。若库中既无 `1000`、也没有任何
  **启用中的** `role=100` 账号（角色被逐个改过、或仅存的 `100` 均被禁用），迁移无法自动完成，
  会打一条 `SysLog` 告警指向本节的人工升级（「有 `100` 但全部禁用」会单独告警，避免被误判为
  无关；空库无任何用户属正常初装，静默 no-op、不告警）：`1000` 是唯一内置档、无人可创建
  （`CreateUser` 要求新角色严格小于操作者角色），一旦缺失不会自动恢复。

**取舍**：`canManageTargetRole` 采用严格 `>`（doc §6.2④ 写的是 `myRole >= 1000 ? 全放行 :
myRole > targetRole`）；差别只在 `target=1000`：严格 `>` 下无人可操作 `1000`，与权限矩阵
「系统管理员列全 ❌」一致，且 `1000` 之间互不操作。副作用是「最后一个 root」不变量在产品路径
已不可达，退化为纯模型层兜底（`model/user_multi_root_fork_test.go` 仍覆盖）。

- **读路径也一并收紧**：`canManageTargetRole` 也用于读接口（`GetUser` 详情、管理员查看他人
  2FA/passkey/OAuth 状态），故 `100` 从此**无法查看同为 `100` 的账号详情**（此前 `myRole==100`
  放行），UI 上表现为点同类超管详情报 403。这是「同级互不可操作」的连带结果，属有意收紧；
  如需超管互相可见，应单独放宽读路径而非回退本规则。
- **自己那一行也不可操作**：严格 `>` 下 `canManageTargetRole(myRole, myRole)` 恒为 `false`，
  而统一编辑（`controller/user_management_fork.go`）、重置 passkey / 停用 2FA / 查看 OAuth
  绑定、`ManageUser` 各管理动作的守卫**都没有 self 例外**。前端「用户管理」列表已按同一口径
  门控编辑入口：`web/src/features/users/components/data-table-row-actions.tsx` 用
  `canManage = (currentUser?.role ?? 0) > user.role` 决定是否渲染 Edit，同级（含自身）与
  更高级目标不再展示编辑按钮，避免点击后稳定 403。这是「同级互不可操作」的必然结果（此前
  `myRole==100` 放行），属有意收紧：对自己的操作一律走个人设置 / `/self` 接口，不经
  「用户管理」抽屉。如需放开，应在读 / 写守卫上显式加 self 白名单，而非回退 `>` 规则。
- **自删规则分两层、属刻意设计**：模型层 `delete(identity)` 守卫只挡 `1000`，保的是「唯一内置
  `1000`」不变量；`100` 的自删由 `service/security_verification.go` 的 `AccountDelete` scope
  （`role >= 100` 即 `ErrVerificationForbidden`）负责。两层分工不同，不要为了「看起来一致」
  把模型层改成 `>= 100`。
- **已知缺口（未修）**：`1000` 的「唯一内置」只靠应用层保证（`PostSetup` 的 `RootUserExists`
  检查 + `CreateUser` 的 `user.Role >= myRole`），库上无唯一约束；并发初始引导（`constant.Setup`
  置位前的两个 `PostSetup`）理论上可建出两个 `1000`。首装一次性、风险极低，暂不加约束。

**改动**：19 个后端文件——`common/constants.go`、`model/main.go`、`controller/setup.go`、
`model/user.go`、`controller/user.go`、`controller/user_management_fork.go`、
`controller/model_meta.go`、`controller/channel-test.go`、`model/audit_log.go`、
`model/user_quota_adjustment.go`、`service/security_verification.go`、
`service/security_verification_fork.go`、`service/user_notify.go`，以及 6 个角色相关测试，
外加 `middleware/auth_test.go`（补 `1000` 档位放行断言）。
另新增存量库迁移 `model/role_migration_fork.go`（及 `model/role_migration_fork_test.go`），
在 `main.go` 的 `InitResources()` 内、`common.InitRedisClient()` 之后（master-only 段）调用。
前端配套（`web/`，让上游自带控制台认第四档 `1000`）改 26 个文件（18 个带 `[FORK]` 标记的
代码文件 + 7 个语言包 + 1 个用例）：`lib/roles.ts`、
`features/users/constants.ts`（角色常量与徽标）、`lib/admin-permissions.ts`、
`i18n/static-keys.ts`（登记 `System Admin` 动态键）、`components/profile-dropdown.tsx`、4 个路由守卫 `routes/_authenticated/{system-info,request-processing,task-plugins}/index.tsx`
与 `system-settings/route.tsx`、`features/usage-logs/audit/lib/audit-details.ts`（审计角色名 +
3 处 allowlist）、`features/users/components/{data-table-row-actions,users-mutate-drawer}.tsx`、
`features/channels/index.tsx`、`features/channels/components/drawers/channel-mutate-drawer.tsx`、
`features/model-pricing/api.ts`、`features/system-info/hooks/use-node-sync.ts`、
`features/system-settings/request-policies/related-policy-link.tsx`、
`features/usage-logs/components/usage-logs-provider.tsx`、
`features/users/components/__tests__/permissions.test.tsx`（补 `1000` 用例），
以及 7 个 `i18n/locales/{en,zh,zh-TW,fr,ru,ja,vi}.json`
（加 `System Admin` 标签键）。要点是「`>= ROLE.SUPER_ADMIN` 才算超管」——上游多处用 `===` 等值，
`1000` 会被当成普通用户而丢掉超管 UI / 被重定向到 `/403`。

**验证**：

```bash
go build ./...
go test ./middleware/... ./controller/... ./model/... ./service/...   # 全绿（含 middleware 的 1000 档位放行）
(cd web && bun run typecheck && bun run build)                        # 前端 1000 档位改动
(cd web && bun run test)                                              # 前端用例全绿
```

`middleware/auth_test.go` 的 `TestDashboardAuthRejectsRedisRoleTampering` 角色表已加入 `1000`，
断言 `RootAuth`/`AdminAuth` 对系统管理员放行（按 `>= RoleRootUser` 判定）；前端
`features/users/components/__tests__/permissions.test.tsx` 增补 `1000`（系统管理员）可编辑
管理员权限的用例。这两处专门覆盖「`1000` 不能被当成普通用户」这一改动的成败点。

`model/user_multi_root_fork_test.go`、`controller/user_multi_root_fork_test.go`、
`controller/user_unified_update_fork_test.go`、`controller/user_manage_test.go`、
`controller/security_account_test.go`、`controller/security_enrollment_test.go` 的角色断言
已按四档语义更新。

启动迁移相关回归在 `model/role_migration_fork_test.go`：`MigrateLegacyRootRole` 原先放在
`InitDB()`（`common.InitRedisClient()` 之前）会因 `RDB` 未就绪 panic 的缺陷，由
`TestMigrateLegacyRootRoleDoesNotPanicWhenRedisClientMissing` 覆盖（`RedisEnabled=true` 且
`RDB=nil` 时迁移不 panic、角色照常升级）；`TestInitDBMasterNodeOnFreshDatabase`（master 节点 +
空 SQLite → `InitDB()` 必须成功且建出 `users` 表）回归全新库初始化。

**未迁移 / 需人工确认**：存量安装（只有 `100`、已有 setup 记录）由启动迁移
`MigrateLegacyRootRole`（`model/role_migration_fork.go`）自动把内置 admin 从 `100` 升为
`1000`，仅 master 节点执行、幂等。若存量库有多个 `100`（旧版允许多 root），迁移按
`username='root'`（且 `role=100`）、再 `id` 最小挑一个，若内置账号并非这两个之一
（如已删除重建过、或被改成别的角色），迁移可能选错对象，仍需人工确认；`security_verification.go`
的 account delete 门由 `== 100` 改 `>= 100`，即 `100` 也不可自删（与 `1000` 同权）。

**人工升级（迁移无法自动完成时）**：启动日志出现
`role migration: no system admin (1000) and no upgradable role=100 user among ... cannot auto-upgrade`，
说明库中既无 `1000`、也没有任何可升级的 `role=100` 账号。确认目标账号后**只改一个**
（`1000` 是唯一内置档）：

```sql
-- 1. 先确认当前没有 1000（应返回 0 行）：
SELECT id, username, role FROM users WHERE role = 1000;
-- 2. 按 id 精确升级要保护的账号（示例 id=1，请替换为实际值）：
UPDATE users SET role = 1000 WHERE id = 1 AND role = 100;
```

改完重启 master 节点即可，迁移会因为已存在 `1000` 而跳过。同一句话也适用于「误把唯一
`1000` 降成了 `100`、又没有任何 `100` 账号可供自动升级」的场景。
### 十七、渠道亲和的会话保持：gjson_hash 与 scope_source（`feat/affinity-prefix-hash`）

**上游行为**：渠道亲和（`service/channel_affinity.go`）的 `key_sources` 只有四种取值方式
（`context_int` / `context_string` / `request_header` / `gjson`），建键段 `buildChannelAffinityCacheKeySuffix`
只拼「规则名:模型:分组:取值」四段，**键里没有用户维度**。

**问题**（两个独立缺口）：

1. **命中率**：多数 agent 客户端（openCode、gemini-cli、国产 IDE 等）不向我们发任何会话头，
   `gjson` 又只能取原文，没有可取、又稳定、又短的会话标识 → 这些客户端全部落空，亲和不起作用。
2. **跨用户串**：`gjson_hash` 只看内容，两个用户发完全相同的 body 会派生同一个键 → 绑到同一条渠道；
   而 `usingGroup` 是套餐组，同组共享，起不到隔离作用。

**做法**（代码只提供能力，规则由 `token-master/migrations/gateway/*_channel_affinity_rules.sql` 写库）：

- **`gjson_hash` 取值方式**（`service/channel_affinity_hash_fork.go`）：从请求体 `messages` 取「首条
  system + 首条 user」的稳定签名，`SHA1(system + "\x00" + user)` 前 16 hex。追加历史不变、同一 agent
  的不同对话不同、多模态图片 URL 变化不漂移（**带 `text` 字段的片段入正文**——`text` / `input_text` /
  `output_text` 类型名不同但都是正文字；其余非文本 part 只入 `[type]` 占位）。**不取 `user` /
  `metadata.user_id`**：那是用户级粒度，会把该用户的并行对话钉到同一条渠道。
  `key_sources[].path` 指消息数组路径，留空即 `messages`；Responses 风格可配 `input`（元素同为
  `{role, content}`）。Claude `/v1/messages` 的顶层 `system` 不在 messages 里，不参与签名。
  内存上只投影 `role` 列再按索引取命中的那条 content，不把整个 messages 数组解成结构体；
  数组里出现畸形元素（缺 `role` / `null` / 非对象）时投影会缩短、索引对不上，这种请求退回整段
  解码，派生结果与旧实现一致。探测次数封顶 `affinitySignatureMaxProbe`（64）：每次探测都要扫一遍
  body，前面一串空 content 时不做上限会退化成 O(N²)，超限就放弃派生（退回无亲和；即便只差一侧
  签名——例如命中了 system、后面的 user 一直为空——也不拿半截签名建键，那会把同一 system 下的
  不同对话绑到同一条渠道）。
- **`scope_source` 作用域段**（`ChannelAffinityRule` 新字段 + 建键多一段）：把服务端认证得出的一个维度
  拼在 `affinityValue` 之前。用 `context_int` + `"id"`（= `user_id`）；**不用 `token_id`**——密钥只能删建
  不能改（重建即换 id、亲和全断），且 playground 的临时 Token 没有 `Id`（恒 0 → `context_int` 返回空串）。
  `scope_source` 为空时整段省略，键与旧版**逐字节一致**，老绑定不失效；非空时写成 `<len>:<value>`
  （长度前缀），避免 scope 自身含 `:` 时与取值段拼出同一个键。
  **只接受 `context_int` / `context_string`**：作用域必须是客户端不可伪造的，配成 `request_header` /
  `gjson` 这类可伪造来源、或运行时取不到值（如某条链路没有认证上下文），**整条规则被跳过**而不是
  退回无作用域——那等于把该规则要防的跨用户串放回来。跳过会记进 request_policy 事件
  （`scope_source_not_server_side` / `scope_value_missing`），不刷全局日志。
  **只有按内容派生键的规则才需要它**（当前只有 `prefix hash fallback`）；codex / claude / known agents
  的键本含客户端/用户维度，不加 scope（`claude` 的 `metadata.user_id` 已是用户级，再加用户级 scope 冗余）。
  后台可视化编辑器可编辑 `gjson_hash`（含 path），`scope_source` 目前只做类型透传、不在表单里露出。

**为什么不把规则写进 `channelAffinitySetting.Rules` 代码默认值**：规则是运营配置，会随新接入的 agent 变，
不该跟发版绑定；且 `rules` 在库里是整体替换语义，一旦写过库代码默认值就永久失效，两套来源只会打架。
规则一律走 goose 迁移（`migrations/gateway/`，随 `migrate-gateway` 部署、热生效、`goose down` 可回滚）。

**改动**：`service/channel_affinity.go`（`gjson` 分支改用 `readAffinityJSONValue`、新增 `gjson_hash` 分支、
建键加 `scopeValue` 参与长度前缀、`GetPreferredChannelByAffinity` 取 scope 并对非法/缺失作用域跳过规则，
5 处 `[FORK]`）、
`setting/operation_setting/channel_affinity_setting.go`（`Type` 注释补 `gjson_hash`、`ChannelAffinityRule`
加 `ScopeSource`，2 处 `[FORK]`）；新增 `service/channel_affinity_hash_fork.go`（取值实现）与
`service/channel_affinity_hash_fork_test.go`（`gjson_hash` + `scope_source` 语义、自定义 path）；
`service/channel_affinity_template_test.go` 补 scope 端到端用例（不同 user 不命中同渠道、取不到
作用域时不退回无作用域键）；前端 `web/src/features/system-settings/general/channel-affinity/`
（`KeySource.type` 联合与编辑器选项补 `gjson_hash`，`AffinityRule.scope_source` 类型透传）。

**部署顺序**：必须「先换含 `gjson_hash` 的镜像 → 再跑 `migrate-gateway`」。旧镜像把 `gjson_hash` /
`scope_source` 当未知类型/字段静默跳过，规则不报错但不生效。

**两个行为变化**（都不涉及历史数据；仅影响“规则是否生效”与“本轮是否命中缓存”）：

- `scope_source.type` 只接受 `context_int` / `context_string`；配错或运行时取不到值，整条规则跳过
  （记 `scope_source_not_server_side` / `scope_value_missing` 事件），不退回无作用域。
- 带 scope 的键多了长度前缀 `<len>:<scope>`，旧键自然过期，不影响正确性；不带 scope 的键不变。

### 十八、依赖与基础镜像安全修复（CVE）

交付方 token-master 在 `quay.io/levydotvip/new-api` 交付前做 SBOM/漏洞扫描（trivy，基于 debian 12 /
bookworm），扫出 CRITICAL / HIGH，分 Go 依赖与 Debian 系统包两类。目标：可修项清零。

**A. Go 依赖（root 模块 `go.mod` / `go.sum`）**——`go get` 后 `go mod tidy && go build ./...` 通过。

| 模块 | 修复前 | 修复后 | 对应 CVE（OSV 修复版本） |
|---|---|---|---|
| `golang.org/x/net` | v0.55.0 | v0.62.0 | CVE-2026-39821（0.57.0）、46600（0.56.0）、78669（0.60.0）、78661 / 97045（0.62.0）等 |
| `golang.org/x/crypto` | v0.52.0 | v0.58.0 | CVE-2026-56854（0.55.0）、56855 / 78662（0.56.0） |
| `golang.org/x/text` | v0.37.0 | v0.43.0 | CVE-2026-56852（0.39.0）、56851（0.41.0） |
| `golang.org/x/image` | v0.41.0 | v0.45.0 | CVE-2026-46603（0.45.0） |

另连带抬升 `golang.org/x/sync` v0.20.0→v0.24.0、`golang.org/x/sys` v0.45.0→v0.49.0（MVS 自动）。

> **与请求的差异（已核对 OSV / govulncheck）**：请求给的 `golang.org/x/crypto@v0.55.0` 与
> `golang.org/x/text@v0.41.0` 无法一命令落地——`golang.org/x/net@v0.62.0` 的 go.mod 要求
> `x/crypto ≥ v0.58.0`、`x/text ≥ v0.43.0`，故按 MVS 取上界（三者互不冲突，且均 ≥ 各 CVE 修复版本）。
> `relaykit` 的 `x/text` 同样已从 v0.35.0 抬到 v0.41.0——这是该模块 `go 1.25.1` 下可用的最高修复版
> （v0.42.0 起自身要求 `go 1.26.0`，抬它会把 relaykit 的最低 Go 版本一并抬上去）。root 模块 MVS 后
> 二进制里的 x/text 为 v0.43.0；relaykit 作为独立模块解析依赖图时不再落到 v0.35.0。

**B. Debian 基础镜像 deb 包**——`Dockerfile` 基础镜像层加 `apt-get -y upgrade`（`# [FORK]` 注释），
从 bookworm 仓库拉安全补丁；本地 `docker build` + `dpkg-query` 已确认到达目标版本：

libgnutls30 `3.7.9-2+deb12u7`、perl-base `5.36.0-7+deb12u4`、libpcre2-8-0 `10.42-1+deb12u2`、
libpam* `1.5.2-6+deb12u3`、apt / libapt-pkg6.0 `2.6.2`、libcap2 `1:2.66-4+deb12u3+b1`、
libzstd1 `1.5.4+dfsg2-5+deb12u1`。

**未修（Debian 尚无补丁，交付方按 not_affected 评估，非阻塞）**：util-linux 系列、gzip、libacl1、
ncurses / tinfo、libsystemd0 / libudev1、wget、libtcl——`apt-get upgrade` 后版本不变，已核对。

**C. 连带修复（govulncheck 另发现的 3 个「可达」漏洞，经确认后一并修）**：
`github.com/andybalholm/brotli` v1.2.0→v1.2.7（GO-2026-6888）、
`github.com/klauspost/compress` v1.18.7→v1.20.2（GO-2026-6865）、
`github.com/gorilla/websocket` v1.5.3→v1.5.4-0.20240701034025-d67f41855da4（GO-2026-6278，该模块无修复 tag，只能用伪版本）。

**残余（govulncheck：非可达，未处理）**：`go.opentelemetry.io/otel` v1.41.0（CVE-2026-128085 / 128086 / 41178，
修复 v1.47.0，仅「require / import 但未调用」级别，不在本次 A/B 范围）；
`golang.org/x/crypto/openpgp` GO-2026-5932（非 CVE，仅弃用告警，无别名，扫描器不计 CVE）。

改动：`go.mod` / `go.sum`（依赖，已在上表登记）、`relaykit/go.mod` / `relaykit/go.sum`
（`x/text` 抬到 v0.41.0，见 A 节注）、`Dockerfile`（基础镜像层，`# [FORK]` 1 处；
该标记是 `#` 注释，不计入「标记约定」的 `--include="*.go"` 口径）。

**验证（CR 复核补充）**

- 依赖图自洽：root 与 `relaykit` 各自 `GOWORK=off go mod tidy -diff` 均无输出，即 `go.mod` / `go.sum` 与 tidy 结果完全一致。
- 构建：root 与 `relaykit` / `tokenkit` 各自 `GOWORK=off go build ./...` 均通过，`relaykit` 独立性未破坏。
- 测试：`make test`（root 60 个包 `ok` + `relaykit` + `tokenkit`）全绿，`FAIL=0`。
- A 节判断印证：实测 `golang.org/x/net@v0.62.0` 的 go.mod 要求 `x/crypto ≥ v0.58.0`、`x/sys ≥ v0.49.0`、`x/term v0.47.0`、`x/text ≥ v0.43.0`，故无法按请求钉到 `v0.55.0` / `v0.41.0`。
- OSV 抽查属实：`GO-2026-6888`（brotli，修 v1.2.7）、`GO-2026-6865`（compress，修 v1.20.2）、`GO-2026-6278`（websocket，修于提交 `d67f4185`）、`CVE-2026-39821`（x/net idna，别名 GO-2026-5026）。
- C 节跨版本复核（已读 changelog）：`brotli` v1.2.0→v1.2.7 为补丁级；`compress` v1.18.7→v1.20.2 跨两个 minor，仓库内仅 `middleware/gzip.go` 用到 `klauspost/compress/zstd` 的稳定解码 API（`zstd.NewReader` + `WithDecoder*`），无破坏性变更；`websocket` 伪版本能被 `go build` 解析成功即证明该提交存在。
- `go.sum` 除目标模块外新增的若干 `h1:` 条目（docker / moby / containerd / elastic / ory 等）是 `go mod tidy` 为 goose 依赖图补齐的既有传递哈希，**不含版本变更**，不影响实际编入代码。

**已知取舍**：`Dockerfile` 基础镜像本以 digest 固定（可复现）；B 节的 `apt-get -y upgrade` 在构建当天拉
bookworm 最新补丁包，因此**构建当天**的镜像会带上当时的最新补丁。

但 CI（`.github/workflows/quay-publish.yml`）用 GHA 层缓存（`cache-from` / `cache-to: type=gha,mode=max`），
该 apt 层没有参与缓存键的入参（无 `ARG`，也未改基础 digest）。按 BuildKit 语义，指令文本与父层不变时
该 `RUN` 层会被复用，**同一 digest 在后续 CI 重建不会重新执行 `apt-get upgrade`**——bookworm 之后发布的
新补丁不会自动进镜像，镜像内容趋于稳定、而非随日期漂移（此前「不同日期构建内容不一致」的表述据此更正）。

- 补丁刷新因此依赖**主动动作**：更新基础镜像 digest，或给该 `RUN` 加 cache-bust（新增 `ARG` 并由 CI 传
  `--build-arg`），或对该构建阶段用 `--no-cache-filter`。本次选择保留 `apt-get -y upgrade`、不改基础 digest，
  需要刷新时再更新 digest。
- B 节列出的目标版本为构建时快照；trivy 证据只是**构建当时**本地镜像的包版本快照，未与出厂镜像 digest
  绑定，故该扫描结论只对当次构建负责，发布前应以实际构建出的 digest 重新扫描为准。

**勿回退提醒**：`gorilla/websocket` 的伪版本 `v1.5.4-0.20240701034025-d67f41855da4` 形状本身即说明 `v1.5.3` 早于修复提交；OSV 页面把修复版本标为 `v1.5.3` 与实际不符，不可据此回落至 `v1.5.3`。

### 十九、dashboard access_token 有效期可配置

上游把 dashboard 的 access_token（`service/auth_token.go` 签发）有效期硬编码为 **15 分钟**
（`const AccessTokenTTL = 15 * time.Minute`），没有环境变量可调。交付方需要放宽到 **120 分钟（2 小时）**，
但默认仍要与上游一致（15 分钟）。

**做法**（未配置时与上游完全一致）：

- `common/constants.go`：新增常量 `DefaultAccessTokenTTLMinutes = 15` 与包级变量 `AccessTokenTTLMinutes`；
- `common/init.go`：`initUserSessionSettings()` 用既有的 `positiveUserSessionEnv` 读 `ACCESS_TOKEN_TTL_MINUTES`
  （非法或 ≤0 回退默认 15，与其它 `USER_SESSION_*` 环境变量共用同一套校验与告警），随后加**上限保护**：
  超过 **7 天（10080 分钟）** 记录 `SysError` 并回退默认 15。上限同时消除了
  `time.Duration(minutes) * time.Minute` 的 int64 溢出风险——超大正值（如 `200000000`）会回绕成负有效期，
  使新签发的 access_token 立即过期、登录后请求直接 401；
- `service/auth_token.go`：删掉硬编码常量 `AccessTokenTTL`，`IssueAccessToken` 改用
  `time.Duration(common.AccessTokenTTLMinutes) * time.Minute`。

环境变量：`ACCESS_TOKEN_TTL_MINUTES`（单位分钟，默认 15，上限 10080）。`120` ⇒ 2 小时。
`.env.example`、`docker-compose.yml` 的 `USER_SESSION_*` 段与 `docs/authentication.md` 已同步该变量说明。

**已知缺口 / 代价**：只改服务端**签发**有效期，验签只看 JWT 自带的 `exp`，已签发的旧 token 不受影响；
本仓库前端刷新阈值取自服务端下发的 `access_expires_at`，不硬编码 15 分钟，无需同步。将来若接入其它客户端或网关，
其自身硬编码的「提前刷新」阈值需自行核对（刷新本身无害，只是更频繁）。

### 二十、创建 Token 的响应回带 id 与明文 key（`feat/token-create-returns-key`）

**上游行为**：`POST /api/token/` 成功时只回 `{"success": true, "message": ""}` —— **`data` 都没有**，
既不给新建令牌的 `id`，也不给 `key`。要拿明文得再调 `POST /api/token/:id/key`，而前端连 id 都不知道，
只能重拉列表取第一条（`GetAllUserTokens` 按 `id desc`）。

**需求**：`token-master` 的管理端与个人端改成「密钥一律不可揭示」后，创建成功那一屏是用户唯一能拿到
自己 key 的地方。原先的重拉列表方案有两个问题：① 依赖上游排序（虽然 `Order("id desc")` 是原生写法、
不是 fork 加的，但仍是跨仓隐性契约）；② **同用户并发创建会取错** —— 多标签页或双击保存时，两个请求
各自重拉都看到同一个「最新」令牌，A 的弹窗展示的是 B 建的那把。用户按「用途 A / 额度 100」点的保存，
拿到却是另一把，用途额度全对不上。

**做法**：`AddToken` 末尾把裸 `c.JSON` 换成 `common.ApiSuccess`，响应带 `{"id": cleanToken.Id, "key": cleanToken.Key}`。
`cleanToken.Id` 在上一行 `params["id"] = cleanToken.Id` 里本来就已经有，不需要额外查库。

- **必须是 `common.ApiSuccess`，不能继续用裸 `c.JSON`**：前端 `request<T>` 解的是 `data` 字段，
  平铺在顶层的 `id` / `key` 取不到。
- **`key` 是 48 位裸值、不带 `sk-`**：与 `POST /api/token/:id/key` 的 `data.key` 同口径，
  `tokens.key` 存的就是裸值（`common.GenerateKey()` = `GenerateRandomCharsKey(48)`，字符集 `0-9a-zA-Z`）。
- **失败路径一律不带 `data`**：`AddToken` 前面每个 `return` 走的都是 `ApiErrorT` / `ApiError`，
  响应体只有 `success` / `message`，不会让前端拿到空 id 去查一个不存在的令牌。有测试钉住。
- **明文按调用方分流**：`id` 给所有调用方，`key` 只给「浏览器会话 / legacy 令牌 /
  显式带 `api_key:reveal` 的访问令牌」。三者都没有、但带着 `api_key:write` 的 scoped 令牌只回 `id`。
  不这样做就是进一级权限提升：`POST /api/token/` 只要 `api_key:write`，而 `POST /api/token/:id/key`、
  `POST /api/token/batch/keys` 都要 `api_key:reveal`——write-only 令牌可以靠创建响应拿到一把能直接
  消耗本人额度的明文，等于绕过 reveal 要求。判断依据是 `middleware/auth.go` 写进 context 的三个 key：
  `use_access_token` / `access_token_legacy` / `access_token_scopes`。

**为什么不选「只回 id、前端再调 `/:id/key`」**：多一次往返；且 `/api/token/:id/key` 挂着
`CriticalRateLimit`（`router/api-router.go`），多消耗一次紧的限流额度；还会多一条 `token.key_view`
审计——而创建者就是本人、同一个请求内，那条审计没有信息增量。直接回明文更短也更准。

**为什么敢把明文放进创建响应**：核实过响应体不落任何地方。

- `middleware/audit.go` 的 `TokenOperationAudit` 只把 body 缓存在内存（≤64KB）里解析 `success`
  字段，注释明写 "neither bodies nor raw errors are persisted"；`auditResponseSuccess` 之外没有任何
  把 body 写进 `entry.Content` / `entry.Other` 的路径（`grep 'writer\.body' middleware/audit.go` 可复核）。
- BFF 透传代理（`token-master/bff/src/modules/newapi/newapi-proxy.controller.ts`）不记响应体。
- nginx `access_log` 只记 URL 与方法，POST body 默认不记。

**已知取舍**：创建路由只补了 `middleware.DisableCache()`（CR R2），没补 `CriticalRateLimit()`。

- **限流不能直接加**：`CT` 桶是 20 次/20 分钟、**按 IP 全局计**（`common/constants.go`
  `CriticalRateLimitNum`），而控制台批量创建是循环发请求（`web/src/features/keys/components/api-keys-mutate-drawer.tsx`
  的 `for i < tokenCount`），加上去会打断批量创建。限流若要加，得另设按用户的独立桶。
- **`DisableCache` 已补**：`router/api-router.go` 的 `POST /api/token/` 现在与 `/:id/key`、`/batch/keys`
  一致地带 `Cache-Control: no-store`。含密响应不该有两种口径；这一行没有批量创建的副作用。

**风险**：这是本 fork 唯一一处**批量下发到创建响应**的明文。任何人给 `AddToken` 附近加 body 日志
都会泄全站密钥，代码里已加 `[FORK]` 注释声明。真出事时先查 `AddToken` 附近有没有新增 logger。

**改动**：`controller/token.go`（2 处 `[FORK]`，`AddToken` 响应体与明文分流）；
`controller/token_test.go` 新增三条（3 处 `[FORK]`）：
`TestAddTokenReturnsIdAndPlaintextKey`（响应 id = 库里 id、key 为 48 位明文、不含 `****`、不带 `sk-`）、
`TestAddTokenFailureHasNoData`（超长 name 命中第一道校验时响应不带 `data`）、
`TestAddTokenKeyOnlyForCallersAllowedToReveal`（经真实路由 + `UserAuth`：write-only 令牌只回 `id`，
带 `api_key:reveal` 才回 `key`）；
`router/api-router.go`（创建路由补 `middleware.DisableCache()`）。

**验证**：

```bash
export PATH="/opt/homebrew/bin:$PATH"
GOWORK=off go test ./controller -run 'TestAddToken' -count=1 -v
GOWORK=off go test ./controller -count=1                     # 全包，含既有 AddToken 调用
GOWORK=off go test ./router -count=1
GOWORK=off go build ./... && GOWORK=off go vet ./controller ./router
grep -n 'writer\.body' middleware/audit.go                    # 只应出现在 auditResponseSuccess 与长度判断处
```

变异验证（临时改完即还原，工作树无残留）：

- 把 `key` 换成 `GetMaskedKey()` → `TestAddTokenReturnsIdAndPlaintextKey` 的 4 条断言同时变红；
- 把超长 name 分支改回 `ApiSuccess` → `TestAddTokenFailureHasNoData` 变红；
- 把分流改成无条件 `data["key"] = cleanToken.Key` → `TestAddTokenKeyOnlyForCallersAllowedToReveal`
  的 `write-only` 子用例变红（响应里出现了 48 位明文）。

**部署**：不改表、不改 AutoMigrate，**但必须重新构建并替换网关镜像**。旧镜像仍只回 `success`，
前端 `createToken` 拿到的 `data` 是 `undefined`；`token-master/web` 的 `createdKeyFromCreateResult`
对它返回 null、不打开「创建成功」弹窗（不崩，但用户看不到 key）。人工冒烟：在个人端创建一把密钥，
响应 `data` 应有正整数 `id` 与 48 位 `key`、不含 `****`、不带 `sk-`。

### 二十一、同用户同设备登录复用会话（`feat/session-device-reuse`）

**问题**：上游每次登录成功都 INSERT 一条 `user_sessions`，只有主动登出或 30 天到期才释放；默认单用户
活跃上限 `USER_SESSION_ACTIVE_LIMIT=50`，且超限是**拒绝登录（409 `AUTH_SESSION_LIMIT`）**而非踢最旧。
BFF 的会话 7 天就到期、关浏览器也不通知上游，长期累积后同一账号的所有人都登不上去。

**做法**：登录请求接受可选的 `device_id`（BFF 从 `tm_device` cookie 透传），命中同用户同设备仍在有效期
内的活跃会话时，复用旧行、只轮换 refresh 凭证并滑动有效期，不再新增行、不占用活跃/签发配额。

- `model/user_session.go`：`UserSession` 新增 `DeviceID`（`varchar(64)`，普通索引 `idx_user_sessions_device_id`）。
  属 AutoMigrate 列，无需手写迁移。
- `model/user_session_device_fork.go`：`FindReusableUserSession` / `ReuseUserSession` 及事务内复用版本
  `reuseUserSessionWithTx`。
  轮换用 `UPDATE ... WHERE refresh_hash = 读到的旧 hash` 做 CAS，并**清空** `previous_refresh_hash` /
  `previous_valid_until`，不再保留 30 秒宽限：复用与旧会话共用同一行，旧凭证若留在 previous，
  宽限期外重放会被 `RotateUserSessionRefresh` 判定为重放并吊销整行，把刚登录成功的会话一起登出。
  清空后旧凭证只会得到 `ErrUserSessionRefreshInvalid`，影响范围回到旧凭证自身。CAS 冲突说明该行
  已被另一个并发登录或刷新轮换，**不再二次轮换**，冲突方直接返回 `ErrUserSessionInactive`，由
  调用方回退新建会话；两条并发登录因此各自持有独立 SID，最终 cookie 一定与数据库一致。
- `service/auth_session.go`：新增 `CreateLoginSessionWithDevice` / `CreateLoginSessionAtAuthVersionWithDevice`，
  复用优先于上限检查；旧函数转调空 `device_id`，行为与上游一致。`device_id` 在服务层按 `varchar(64)`
  归一（去空白 + 截断），保证查询值与入库值一致。`controller/user.go` 只保留
  「`expectedAuthVersion > 0` / `= 0`」二分，两条都调用带 device 的入口（空 `device_id` 等价上游行为）。
- `service/login_verification.go` + `model/login_verification.go`：2FA 验证与 passkey 共用的
  `CreateUserSessionFromLoginFlow` 在**进入事务前**先查同设备会话快照，命中则用该快照的 `refresh_hash`
  在事务内做 CAS 完成复用、跳过上限与新建。不在事务内重读：同一用户的 2FA 事务被 `users` 行锁串行化，
  重读拿到的是前一个并发登录已提交的新 hash，CAS 必然成功，两个请求会共用同一 SID、先返回者的 refresh
  凭证被后提交者覆盖；以事务外快照做 CAS 时后提交者条件不成立，回退新建会话，两条并发登录各自持有
  独立 SID。复用同样清空 previous 宽限。该函数回传 `reused`：复用既有会话时 token 签发失败**不得**
  吊销该设备原本有效的会话（与 refresh 轮换路径一致），只有新建的会话行才在签发失败时回收。
- **对外契约变更声明**：`model.CreateUserSessionFromLoginFlow` 返回值由 `error` 改为
  `(reused bool, error)`，并移除不再使用的 `grace` 参数。这是本 fork 的内部 Go API，HTTP 请求/响应与状态码均未改变。
- `controller/user.go`、`controller/login_verification.go`、`controller/passkey.go`：分别从
  `/api/user/login`、`/api/user/login/verify`、`/api/user/login/passkey/finish`、
  `/api/user/passkey/login/finish` 的请求体读取 `device_id`；OAuth/微信等跳转型登录不带该字段。
- 复用旧行时同时把 `login_method` 更新为本次认证方式，否则登录审计会沿用首次登录的方法。

**验证**（实际执行，2026-12-04）：
- `go test ./model/ -run 'TestReuseUserSession|TestCreateUserSessionFromLoginFlow|TestUserSessionDeviceIDUpgrade' -count=1` → ok
  （SQLite）：复用旧行且清空 `previous_refresh_hash`/`previous_valid_until`（旧凭证重放只判无效、
  不吊销整行）、跨用户同设备不复用、已吊销设备会话不复用、拒绝后仍可正常新建；CAS 冲突时放弃复用且
  先完成者的 refresh 凭证仍可继续轮换；会话行被并发删除时返回 `ErrUserSessionInactive` 交给调用方回退新建；
  2FA/passkey 登录期间该设备会话已被并发登录轮换时，复用基于事务外快照做 CAS 冲突判定、回退新建且不覆盖
  对方凭证（`TestCreateUserSessionFromLoginFlowDoesNotOverwriteConcurrentReuse`，已确认修复前失败、修复后通过）。
- **真实 PostgreSQL 18.7 + MySQL 8.0.46（本机容器）各跑两遍**：
  `TEST_POSTGRES_DSN='host=127.0.0.1 port=15432 user=tm password=*** dbname=postgres sslmode=disable' \
   TEST_MYSQL_DSN='root:***@tcp(127.0.0.1:13306)/newapi_test?charset=utf8mb4&parseTime=True&loc=Local' \
   go test ./model/ -run 'TestUserSessionDeviceIDUpgrade' -count=2` → ok。覆盖：
  空库直接 AutoMigrate（`device_id` 列类型与 `idx_user_sessions_device_id` 索引一次建出）、
  旧表升级、同一测试内 AutoMigrate 连跑两次幂等、存量数据保留，以及真实库上的 CAS 冲突放弃复用。
  MySQL 仅验证到 8.0.46；本次只用 `ADD COLUMN` + 普通索引，无版本相关行为，未在最低 5.7.8 上单独跑。
- `go test ./service/ -run 'TestCreateLoginSession' -count=1` → ok（SQLite）：复用轮换、登录方式更新、
  复用跳过上限、不同设备仍受限、旧入口仍每次新建。
- `go test ./controller/ -run 'TestSetupLogin|TestSecurityLoginPasskey|TestLogin' -count=1` → ok。
- OWASP ASVS 5.0 参考：V3 Session Management（会话令牌轮换、重放与失效控制）。本次改动未改变
  令牌生成、cookie 属性或鉴权判定，只影响「登录时复用哪一行、如何轮换凭证」，控制仍全部在
  服务端执行。

**不加联合唯一索引**：SQLite / MySQL / PostgreSQL 的部分唯一索引不可移植；当同设备两次登录都
**未命中**旧行时，并发仍可能各插一条，由服务端 `USER_SESSION_ACTIVE_LIMIT` 兜底。命中旧行时只有
一个请求能完成复用轮换，CAS 冲突方回退新建，不会互相顶掉 refresh 凭证。存量无 `device_id` 的
会话无法归并，等 30 天自然过期，不做迁移。

### 二十二、模型策略：按用户 / 部门控制模型的可见与可用（`feat/model-policy`）

**上游行为**：没有「限制某个成员能用哪些模型」的配置。可用的近似手段只有分组倍率、令牌级模型
限制、渠道分组——都是按「组」或「令牌」划，不能按人、不能按部门，也不能在不影响计费的前提下
只做可见性收敛。

**需求**：管理员配若干条策略，每条包含「效果（允许 / 禁止）+ 适用对象（全部成员 / 指定用户 /
指定部门）+ 模型范围（全部模型 / 指定模型）」，并有一条兜底的默认策略。

**语义**（判定只有 `modelPolicySnapshot.allows` 一份实现）：

```
可用 = 默认策略范围 ∪ 命中的允许策略 − 命中的禁止策略
```

- 同一模型被允许策略和禁止策略同时命中时**禁止优先**；都没命中才回落默认策略。
- 默认策略是 `is_default = true` 的唯一一行（部分唯一索引 `uk_model_policy_default`），不可删、
  不可停用，只能改效果与模型范围（`PUT /api/model-policies/default`）。
- `role >= 100`（超级管理员 100 与系统管理员 1000 同权）短路放行，不进策略，也不计进「全部成员」，
  且不可作为策略的适用对象（`ValidatePolicySubjects` 拒收）。普通管理员 `role = 10` 仍受策略管控。

**四个出口共用一份判定**，避免「广场看得见、一调就 403」：

| 出口 | 位置 |
|---|---|
| 推理请求 | `middleware/distributor.go`，在选路（含钉渠道）之前 |
| `/api/pricing`（模型广场） | `controller/pricing.go` |
| `/v1/models` | `controller/model.go` 的 `ListModels` |
| `/api/user/models`（控制台 / Playground 下拉） | `controller/user.go` 的 `GetUserModels` |
| Responses WebSocket（`GET /v1/responses`） | `relay/responses_websocket.go` 的 `runCall`，每个 `response.create` 判一次——该路由不挂 `middleware.Distribute`，必须自己判 |

判定与快照在 `model/model_policy_fork.go`；策略变化经 `SyncTopicModelPolicies` 通知各节点重编快照。
「全部模型」在快照里落成精确名清单，所以**改动了这份清单的两个 topic 也必须重编**：模型目录
（新增 / 改名 / 软删）走 `SyncTopicModels`，供给面走 `SyncTopicChannels`（渠道新增 / 改模型 / 停用）。
不重编的话，新上架或新渠道的模型对非管理员一直 403。`SyncTopicChannels` 的回调无条件注册——原来
那份被 `MemoryCacheEnabled || IsMasterNode` 包着，无 Redis 的从节点会漏。

**三个取舍，都是有意为之**：

1. **「全部模型」= 渠道在供（`abilities.enabled`）∪ `models` 精确行**（`name_rule = 0` 且未软删）。
   并集而不是只取 `models` 表，是因为「能被调用」由 `abilities` 决定：只取 `models` 会让
   「渠道能服务但未建档」的模型落在策略视野外，默认「允许 + 全部」时被判成范围外而整体 403
   ——升级即回归。并上 `models` 精确行，是为了让「已建档但暂未配渠道」的模型也在范围内，
   否则切到「允许」模式会把它意外判成拒绝。行为由
   `TestDefaultAllCoversAbilityOnlyModel` / `TestDefaultAllIgnoresDisabledAbility` 钉住。

   规则行（前缀 / 后缀 / 包含）**不展开**：它本身不进范围，但它覆盖的具体名只要是渠道在供，就已经
   经 `abilities` 进入范围了——所以「被规则行覆盖、且真有渠道在供」的模型不会被策略挡下。剩下的
   唯一空档是「只被规则行覆盖、没有任何启用渠道」的名字，它本来就调不通，策略判无权不影响结果。
   真要支持展开，得在编译期把每个规则行展开成名字集合，代价是每次重建快照都要扫一遍上游模型名，
   且「展开成什么」本身没有唯一答案。策略**写入**时仍按 `name_rule = 0` 且未软删校验存在性
   （`SaveModelPolicy` / `SaveDefaultModelPolicy`），填规则行或已删模型 id 直接报错。
2. **默认策略只能经 `PUT /api/model-policies/default` 改**。通用 `PUT /api/model-policies/` 见到
   `is_default` 的行直接报错：它的 `name` / `enabled` / `target_all` 都不参与判定（编译期只读
   `effect` / `all_models` / 关联行），从通用路径写进去会出现「列表显示已停用、实际仍然生效」的
   无声不一致。回归用例 `TestUpdateDefaultPolicyRejected`。
3. **快照缺失时放行全部，缺默认策略行时禁止全部**。前者是启动期 DB 不可用（`startupSync` 由
   `SyncTopicLoadFailed` 在首个 tick 重试，窗口很短），不把库故障当用户违规；后者是配置被删，
   退化成全开放会让收紧配置静默失效。

**部门判定依赖 `UserBase.DepartmentId`**：随鉴权缓存一起下发，判定时不回查库。
`ToBaseUser()` 直接拷 `users.department_id`（值类型，不影响 `PublishUserAuthCache` 的
`*a == *b` 一致性比较）；**Redis 关闭时也必须有值**——那条路径不进缓存、不查部门名，但 id
就在 users 行上，漏了就是部门策略静默失效。`userCacheSchemaVersion` 因此从 3 升到 4，**升级后
首次启动全量用户缓存失效一次**（自动重建，无需人工操作）。

**存储**：三张表（`model_policies` / `model_policy_models` / `model_policy_targets`）+ 一条初始
默认策略，走内嵌 goose 迁移 `migrations/postgres/20261204120000_create_model_policies.sql`，
与 `department` 同一机制，**不进 AutoMigrate**、不建外键。因此 SQLite / MySQL 上 `/api/model-policies/*`
会在运行期报「表不存在」——与部门接口同一取舍，见「数据库」一节。

**授权边界**：9 条路由只挂 `middleware.AdminAuth()`（`role >= 10`），产品要求是 `role >= 100`，
由 BFF 的受限前缀收口，与相邻的 `/api/models`、`/api/deployments` 同一做法。直连网关的
`role = 10` 管理员可以自己放宽策略——与那两组接口是同一个威胁模型。访问令牌 scope 已登记在
`middleware/access_token_routes.go`（读 `model:read`、写 `model:write`）。

**改动**：`model/model_policy_fork.go`（判定、快照、写入、校验）、`model/user_cache.go` +
`model/user.go`（`DepartmentId` 随缓存下发）、`controller/model_policy_fork.go`（管理接口）、
`controller/model.go` / `controller/pricing.go` / `controller/user.go`（出口过滤）、
`middleware/distributor.go`（推理拦截）、`middleware/access_token_routes.go`（scope）、
`router/api-router.go`（路由）、`main.go`（启动加载与同步注册）、
`migrations/postgres/20261204120000_create_model_policies.sql`、`i18n/`（403 文案）、
`constant/context_key.go`（部门 id / 角色进上下文）。

**验证**：

```bash
export PATH="/opt/homebrew/bin:$PATH"
GOWORK=off go test ./model ./controller ./middleware -count=1
GOWORK=off go test ./model -run 'Policy' -count=1 -v        # 判定矩阵、快照重建、迁移钉表
GOWORK=off go build ./... && GOWORK=off go vet ./model ./controller ./middleware
```

变异验证（临时改完即还原，工作树无残留）：

- 删掉 `allows()` 里的 `if denied { return false }` → `TestPolicyPrecedenceMatrix` 的「允许+禁止 → 禁止优先」变红；
- 把 distributor 的策略检查挪进 `if !pinned` → `TestDistributePolicyBlocksPinnedRequestForStaff` 变红；
- 删掉 `SaveModelPolicy` 里的 `existing.IsDefault` 守卫 → `TestUpdateDefaultPolicyRejected` 变红；
- 删掉 `GetUserModels` 的 `FilterModelsCached` → `TestGetUserModelsAppliesModelPolicy` 变红。
- 初始默认策略的 INSERT 去掉 `all_models`（还原成列默认 `false`）→ `TestModelPolicySeedIsAllModels` 变红；
- 去掉 `SyncTopicModels` 回调里的 `InitModelPolicyCache()` → `TestModelCatalogSyncRebuildsPolicySnapshot` 变红；
- 去掉 `SaveModelPolicy` 的模型存在性校验 → `TestSaveModelPolicyRejectsInexactModel` 变红；
- 去掉 Update / Delete 对 `gorm.ErrRecordNotFound` 的映射 → `TestMissingPolicyMapsToFriendlyMessage` 变红。

**部署**：需要重新构建镜像并跑迁移。**升级即生效**：初始默认策略是「全部模型 + 允许」，范围是
「渠道在供 ∪ `models` 精确行」，与改动前行为等价——升级不会让任何**渠道正在供给**的模型变成不可用
（包括只被规则行覆盖的那些：只要渠道在供，就已经经 `abilities` 进入范围，见取舍 1）。
### 二十三、镜像版本号构建期自动生成

**问题**：`/api/status` 的 `version` 只在构建参数 `VERSION` 有值时才有内容，交付流水线不注入时为空，无法核对部署的是哪个提交。

**做法**：`Dockerfile` 编译前按 `--build-arg VERSION` > `VERSION` 文件 > `.git/HEAD`（分支 ref、`packed-refs`、detached 三种形态）取值，
生成「日期-短 sha」（UTC 日期，如 `20261207-7c9d980`），经 `-ldflags -X` 写入 `common.Version`；取值只保留 `[A-Za-z0-9._+-]`，含其他字符时置空。
`.dockerignore` 用白名单 `!.git/HEAD` / `!.git/refs` / `!.git/packed-refs` 反向放行这三项，其余 `.git` 全部排除，
避免 `.git/config`（可能含远端凭据）、`hooks`、`worktrees`、`objects` 等进入构建上下文。

**边界**：
- 仓库自带的 `quay-publish.yml` 构建前会写入 `VERSION="$(date -u +%Y%m%d)-$(git rev-parse --short=7 HEAD)"`，因此 CI 镜像同样带「日期-短 sha」；同一提交重建覆盖同名 tag，同一天的不同提交各自独立。
- 源码包没有 `.git`、或从 linked worktree（`.git` 是文件而非目录）构建时，版本为空，按需用 `--build-arg VERSION` 显式指定。
- 版本号取构建当天 UTC 日期，同一 commit 隔天重建会得到不同版本。

**验证**（2026-12-07）：
- 版本解析：在 `golang:1.26.10-alpine` 内对仓库真实 `.git` 执行同一段 `RUN` 逻辑，得到 `20261207-7c9d980`，与 `git rev-parse --short=7 HEAD` 一致；分支 ref / detached / packed-refs / 无 `.git` / `VERSION` 文件 / 含非法字符 6 种输入分别验证。
- 端到端：用本仓库 `Dockerfile` 构建的镜像启动后，`/api/status` 的 `version` 返回 `20261207-49091fa`（该次构建时的 HEAD），证明 `-ldflags -X` 写入生效。
- `.dockerignore`：scratch 构建实测，仅 `.git/HEAD`、`refs`、`packed-refs` 进入上下文。

### 二十四、渠道 base_url 带版本前缀

**上游行为**：`channels.base_url` 只填域名，relay 各 adaptor 固定拼 `/v1`、`/api/paas/v4`
等版本段；管理端控制台还专门警告 base_url 不要以 `/v1` 结尾。第三方代理的版本根不一定是
`/v1`（智谱 v4 是 `/api/paas/v4`、OpenRouter 是 `/api/v1`、火山是 `/api/v3`），运营无法
把真实地址填进去。

**需求**：base_url 由运营填到版本号为止，网关只补端点名（`/chat/completions`、`/models`、
`/messages` 等）。用户填什么版本就用什么版本，不再由网关猜。

**做法**：

- `constant.VersionedBaseURLPrefixes` 是唯一判定表，覆盖 13 个类型：OpenAI、Anthropic、
  OpenRouter、Moonshot、智谱 v4、零一万物、Cohere、MiniMax、Jina、SiliconFlow、Mistral、
  DeepSeek、xAI；对应的 `ChannelBaseURLs` 默认值同步带版本段。
- 各 adaptor 只拼端点名；需要主机根的端点（DeepSeek 的 `/anthropic`、`/beta`、`/responses`，
  智谱的 `/api/anthropic`、`/api/v1`，Moonshot/MiniMax 的 `/anthropic`）用
  `relaycommon.RootBaseURL` 回退。
- 任务插件（Sora、海螺、xAI 视频）自己拼 `/v1`，所有插件入口统一注入域名根，避免 `/v1/v1`。
- 拉模型清单、OpenAI 账单、渠道测试按同一口径取根/端点；上游倍率同步的 OpenRouter
  模型清单取 `{base}/models`，并兼容存量 `host` / `host/api` 值；`/api/pricing`、
  `/api/ratio_config` 这类主机根端点先去掉 base_url 的版本段再拼，避免 `/v1/api/pricing`。
- 管理端表单按两组写清契约：上面 13 个版本化类型要填到版本号，其余类型（含 vLLM、
  SGLang、Xinference 等 OpenAI 兼容别名）仍只填域名。
- 保存渠道时裁尾斜杠，并校验版本化类型的 `base_url` 必须以版本段结尾；只要求「末尾是
  版本段」（`/v1`、`/v2beta`、`/api/v1`、`/api/paas/v4` 等都算），不限定该类型的固定前缀，
  这样自有兼容代理可以保留自己的版本根（OpenRouter 常是 `/v1`、智谱可能是 `/v4`）。
  缺版本段直接拒绝（不自动补）；局部更新省略 type 时按存量类型校验、省略 base_url 时按
  存量地址校验，避免只改一处绕过。拉模型预览（`POST /api/channel/fetch_models`）与保存
  共用同一归一化与版本段校验，不会带着尾斜杠或 host-only 地址去打上游。错误走
  `common.NewMessage` 的英文 key + 参数，由前端按当前语言翻译；Cloudflare type=1 与特殊
  套餐键例外。历史值由部署仓迁移
  `token-master/migrations/gateway/*_channel_base_url_version_prefix.sql` 补版本前缀并清理。
- 特殊协议——Ali、火山、Gemini、百度、腾讯、讯飞、Cloudflare 类型 39——版本段不在请求路径
  开头，保持上游行为；唯一例外是 type=1 的 Cloudflare AI Gateway 地址，迁移时跳过补前缀，
  因为 openai adaptor 会裁掉带版本类型请求路径里的 `/v1`，而 CF 地址本身已含 `/v1`，
  再补一段就是 `/v1/v1`。

**风险**：**高**。13 类渠道的全部出网请求都经过这条路径；漏改一个 adaptor 是 404，
迁移失败则是存量渠道少一段版本。部署必须停流量 → 换新网关 → 跑迁移 → 抽查
`channels.base_url` → 恢复流量；旧网关配新表单会拼成 `/v1/v1`，web 必须后上。

**merge 上游时**：冲突集中在 `constant/channel.go` 的默认地址表、各 adaptor 的
`GetRequestURL`、`controller/channel_upstream_update.go` 的拉模型分支，以及
`controller/channel.go` 的保存归一化。保留 `VersionedBaseURLPrefixes` 与
`RootBaseURL` 两个符号，按「端点名 vs 主机根」逐处核对，不要退回固定拼版本。

**测试**：`relay/channel_base_url_fork_test.go` 用一张表覆盖 13 类的新旧 URL 等价
（含 Cloudflare 两种类型、DeepSeek 五路、智谱三路、Moonshot/MiniMax 的 Claude 分支）；
迁移结构由部署仓 `migrations/gateway/channel-base-url-version-migration.test.mjs` 断言。
`controller/ratio_sync_test.go` 断言 OpenRouter 默认 base_url 只补 `/models`（含旧值与
自定义代理版本根的兼容）、主机根端点不叠版本段，并用 httptest 跑通 `FetchUpstreamRatios`
的实际请求路径与鉴权头；`controller/channel_test_internal_test.go` 断言保存校验的报错是
`common.Message` key、代理版本根能保存，并锁住「13 个内置默认地址各自以版本段结尾」；
`controller/channel_create_test.go` 覆盖局部更新与换 type 时按生效值校验；
`controller/channel_test_internal_test.go` 另锁住「拉模型预览缺版本段先拒绝、尾斜杠先裁」。

### 二十五、供应关系停供（`other_info.suppressed_models`）

**问题**：平台模型名与渠道上游模型名同名在库里是常态（本地 327 组）。缓存选路的候选表由
`channels.models` 派生，于是：

- 建渠道 / 给渠道新加一个与已有平台模型同名的上游模型时，这个渠道会「碰巧」成为该平台模型的
  供给来源，运营看到的供应表平白多出一个从未被选中过的渠道；
- 在上架页删掉一条「原生同名」的供应关系时，若从 `channels.models` 摘掉模型名，渠道就再不提供
  这个名字，「重新绑定」的依据一起没了。

**做法**：给渠道加一份「停供清单」，存在 `channels.other_info` 的 `suppressed_models` 键里
（`model/ability_suppression_fork.go`），值形态是 JSON 对象 `{模型名: true}`。它**只影响选路**：
不删 `channels.models`、不删 `abilities` 行、不动 `channels.status`。

- **为什么放 `other_info`**：它是渠道内部状态的 KV，现有写入方全是「取一个键、改一个键、写回去」，
  没有整列重建；`GetOtherSettings` 解析失败会主动把整列写成 `{}`，`model_mapping` 又被路由推导
  遍历。`other_info` 是唯一既不被遍历、也不会被清空的列。
- **为什么是对象而不是数组**：BFF 用 PG 文本 `?` 操作符判「键是否存在」，数字数组 `[1,2]` 在文本
  `?` 下命不中，停供会静默失效；对象形态的键只能是字符串，写不出数字数组。
- **读取侧口径**：只认「键 → `true`」的对象形态，其余（数组 / 标量 / 缺键 / 非法 JSON）一律视为
  无停供——宁可多供，不可因脏数据停掉整条供给。名字两侧都 `strings.TrimSpace`：`channels.models`
  是逗号串，`GetModels()` 只 trim 两端、不 trim 每个元素（`" a, b"` 会拆出 `" b"`）。
- **写入口**（七个）：① `AddAbility` 关系已存在时清标记（重新绑定即恢复供给）；②
  `DeleteAbility` 对原生同名只写标记；③ `DeleteModelMetadata` 对原生同名只写标记（别名照旧从
  `models` 摘除）；④ `Channel.Insert` / `BatchInsertChannels` 把本次新增的名字里命中平台模型
  元数据（含前缀 / 后缀 / 包含规则，`MatchesName`）的写进清单；⑤ `Channel.Update` 只处理相对
  旧 `models` 新增的名字（已有名字可能正是显式绑定写进去的，再保存一次渠道不能把它们重新停掉）；
  ⑥ `EditChannelByTag`（按 tag 批量改模型清单）与⑦上游模型自动同步 / 手动应用——这两条不经过
  `Channel.Update()`，都走 `SuppressAddedListedModelsTx(tx, channelId, oldModels)`：在写 `models`
  的同一事务里加锁重读该行、用库里的 `other_info` 作基底。旧清单的来源不同（tag 编辑在更新前按 id
  快照，上游同步在事务内读库），所以助手只收 `channelId` + 旧清单，不在里面猜新旧关系。tag 批量路径
  走 `SuppressAddedListedModelsBatchTx`：平台模型规则整批只读一次（`EditChannelByTag` 会在持 N 个
  行锁时循环 N 次，逐渠道各读一遍等于全扫 `models` 表 N 次）。
- **`Channel.Update()` 把 abilities 重建放进同一事务**：放在提交后重建时，与本事务并发的上架页
  绑定会先插一行、再被这次重建按库里的 `models` 覆盖掉——两个接口都回 200，关系却丢了。
  `UpdateAbilities(tx)` 内部会对同一渠道行再取一次行锁，本事务已持有，可重入（`model_meta.go` /
  `UpdateChannelsByTag` 早已是这种同事务重建写法）。
- **显式别名映射不算「碰巧同名」**：候选名若在生效的 `model_mapping` 里有「键=模型名、目标非空且
  目标≠键」的映射（判据同 `aliasKeyOf`，一次性解析成集合 `aliasModelNamesOf`），跳过停供。
  建渠道 / 复制渠道 / 编辑渠道时同时提交 `models` + `model_mapping` 就是一条显式供给关系，停掉它
  与 MR 初衷（只停「碰巧原生同名」）相反。`Channel.Update` 与 `UpdateChannelColumnsTx` 用写完后
  回读的生效行判定，`Insert` / `BatchInsertChannels` 用渠道自身映射。
- **写 `other_info` 必须在持有渠道行锁的事务里**：现成的 `UpdateChannelOtherInfo` 内部用全局 DB
  重新读该行，与三个写入口已 `lockForUpdate` 住的同一行会自锁。锁已串行化并发写入，所以直接写
  列、不做 CAS；`Channel.Update()` 不是天然的锁持有者，所以它把渠道行写入（`Updates(channel)`）
  与加锁重读 `other_info`、写停供清单放进同一个事务：任一步失败整体回滚，否则停供写失败会留下
  「新 `models` 已经对外供货、接口却返回错误」的半更新。
- **请求体 `other_info` 按键合并，停供清单以库内为准**：`Channel.Update` 不再整列丢弃请求值——
  请求里的键覆盖库内同名键，`suppressed_models` 只由本 fork 的写路径维护（请求里的同名键被忽略）；
  请求没带（空串 / `null` / 非法对象）或只带了停供清单时，库内值原样保留。整列拒写曾让
  `PUT /api/channel` 静默丢弃合法修改，整列写回又会抹掉并发写入的停供清单。
- **`Channel.Update()` 写完后把生效行回读到调用方持有的 `channel`**：控制器用它生成响应 `data`
  与审计 `changed_fields`。只回传 `name` 的部分更新若停留在请求体，未提交的 `models` / `group` /
  `status` 等会以零值出现在响应里，并被误记为「已变更」。事务内那次回读只用于停供判定与重建
  `abilities`，提交后再整体覆盖调用方对象（与改动前 `DB.Model(channel).First(channel, ...)` 的
  契约一致）。
- **选路过滤三处**：缓存路径 `InitChannelCache`（候选表构建，`other_info` 按渠道解析一次，不进
  模型循环）与 `channel_plugin_credential.go` 的「渠道被重新启用时恢复候选」（停供项不能因为重新
  启用回到候选表）；DB 路径 `filterAbilitiesByConstraints`——`MEMORY_CACHE_ENABLED=false` 时选路
  走 `GetChannel`，不在这里过滤会让停供静默失效。
- **`abilities` 行保留**：停供不是删除关系，行还在，`priorityLookup` 也照旧；只是候选表里没有这个
  (渠道, 模型)。

**已知边界**：

- **`abilities` / `channels.models` 派生的读接口仍列出停供关系**：`GetModelConnections`（上架页
  「Bound Channels」）、`GetConfiguredModelChannels`（`configured_channel_count`）、`GetEnabledModels` /
  `GetGroupEnabledModels`（目录与分组模型列表）、定价推导都读这两处。所以停供后的观感是「关系还在、
  渠道仍被列出，但请求不会再派到它」。要让这些读接口也跟随停供，得把过滤下沉到 `UpdateAbilities`
  （不写停供行的 `abilities`），会一并改掉 `FixAbility`、`priorityLookup` 与上架页展示语义，属于
  产品决策，本次不做。
- **`aliasKeyOf` 是启发式判据**：`model_mapping` 里有「键 → 目标 ≠ 键」就当作「本产品上架时写的
  别名」。管理员在渠道接入里手工配的映射（形态完全一样）会被同等对待：删那条关系会连带删掉映射
  键并把模型名从 `models` 摘掉。没有更可靠的标记可用——`AddAbility` 写的就是同一列。
- **停供项不会在模型名离开 `channels.models` 时清理**：清单随渠道反复保存增长。同名模型以后从
  「渠道接入」重新加回会被再次写进停供（与「供应关系只由显式绑定建立」一致）；要恢复供给走上架页
  重新绑定，或手工改 `other_info`。
- 多 group 渠道的已知边界同「九」：`channels.models` 是渠道级列，停供也是渠道级的。

**验证**（2026-12-28，SQLite 内存库）：

- `go build ./...`、`go vet ./model/ ./controller/`、`go test ./model/ ./controller/` 全绿。
- 反证（每条都实际跑过、跑完复原）：反转 `InitChannelCache` 的停供跳过 →
  `TestInitChannelCacheSkipsSuppressedModel` 变红；把 `DeleteModelMetadata` 的 `!aliasKeyOf` 反转 →
  `TestDeleteModelMetadataSuppressesNativeAndKeepsOtherInfo` 变红；`Channel.Update` 的旧 `models`
  换成当前 `models` → `TestChannelUpdateSuppressesOnlyNewlyAddedListedModels` 变红；去掉
  `filterAbilitiesByConstraints` 的停供过滤 → `TestGetChannelSkipsSuppressedModel` 变红。
- 两条「不经过 `Channel.Update()`」的写路径各有回归：`TestEditChannelByTagSuppressesNewlyAddedListedModels`
  与 `TestApplyUpstreamModelUpdatesSuppressesNewlyAddedListedModels`；去掉 `EditChannelByTag` 事务里的
  `SuppressAddedListedModelsTx`、或把 `updateChannelUpstreamModelSettings` 的停供写入去掉，两条各自变红
  （都实际跑过、跑完复原）。
- `Channel.Update()` 的原子性由 `TestChannelUpdateRollsBackRowWhenSuppressionWriteFails` 锁住：用 GORM
  回调给停供那一条 `UPDATE ... other_info` 注入错误，断言 `channels.models` 回滚成旧值；回到
  「先写渠道行、再开停供事务」的旧写法时该用例变红（实跑过、跑完复原）。
- 补建 abilities 行的 priority 规则由 `TestAddAbilityRebuildsMissingAbilityRow` 覆盖（渠道 priority 非 0
  + abilities 行缺失 + 请求另一值）：去掉 `rebuilt` 条件时回显变成 `channels.priority`，用例变红。
- **未跑**：MySQL / PostgreSQL。`TestModelDeletionDatabaseMatrix` 的 mysql / postgres 子用例需要
  `TEST_MYSQL_DSN` / `TEST_POSTGRES_DSN`，本次只有 sqlite 子用例执行（本分支不改 schema，只写
  `other_info` 文本列与 `models` 文本列）。

## 数据库

本 fork **只跑 PostgreSQL**，自动化测试用 SQLite 内存库，MySQL 不在运行范围内。

部门表与模型策略三张表的 goose 迁移**只写 PostgreSQL 一份**（见「数据库迁移（goose）」）。
`department`、`model_policies`、`model_policy_models`、`model_policy_targets` 都已从
AutoMigrate 列表移除，因此用 SQLite / MySQL 跑生产启动会缺这些表——这是有意的，本 fork 不为
PG 之外的库保留兜底。测试库不受影响：各测试自己 AutoMigrate 建表，从不调用 `migrateDB()`。

需要留意的是：上游 new-api 本身支持 SQLite / MySQL ≥ 5.7.8 / PostgreSQL ≥ 9.6，仓库根的
`AGENTS.md` 也要求改动对三库兼容。本 fork 的手写 SQL 与错误判定目前**只按 PG + SQLite 两支写**：

- `controller/department_fork.go` 的 `isDuplicateKey` 只认 Postgres 的 `23505` 与 SQLite 的
  `UNIQUE constraint failed` 文本，没有 MySQL 的 `1062`；
- 同一文件的 `LIKE ... ESCAPE '\'` 转义写法也只保证 PG 与 SQLite。

因此若要把本 fork 部署到 MySQL，这几处必须先补 MySQL 分支并做三库实测。仅在当前 PG 部署下
运行不受影响。

### 独立日志库（ClickHouse）不在本部署范围内

本 fork 只把日志表放在主库（`LOG_SQL_DSN` 不设置，`InitLogDB` 直接 `LOG_DB = DB`）。上游支持的
「独立日志库」——包括 ClickHouse（`LOG_SQL_DSN=clickhouse://…`）——本部署不使用，也没有实测：

- 身份快照新增的列（`display_name` / `department` / `channel_name` / `channel_tag` / `token_owner`）
  已同步进 `model/main.go` 的 ClickHouse 建表语句（`clickHouseLogCreateTableSQL`），保证代码自洽；
- 但**老 ClickHouse 日志库升级不补列**：`CREATE TABLE IF NOT EXISTS` 在已存在的表上是空操作，
  且本 fork 未实现 `ALTER TABLE logs ADD COLUMN`。若将来真的要启用 ClickHouse，必须先补这一步，
  否则老库升级后每条日志写入都会以 `NO_SUCH_COLUMN_IN_TABLE` 失败。
- 不启用 ClickHouse 时，日志表随主库走 PG，由 `migrateDB()` 的 `AutoMigrate`（含 `&Log{}`）
  在建表/启动时建列、补列，不受上述限制影响。

## 改了哪些文件

共 206 个文件（134 个上游文件被改、72 个新增；不含 `fork/` 目录与 `.github/`）。
后端 `.go` / `.sql` 部分 +18744/−502，`web/` 部分 +346/−33（i18n、类型联合、角色四档与亲和编辑器选项）。
（定稿修复把分支新增的 `service/relay_error_fallback.go` 并回 `service/relay_error.go` 并删除，
故新增数比本分支初版少 1。）
（「十四」增量触及 root `main.go`、`middleware/distributor.go`、`service/channel_select.go`、
后端 `i18n/`、`router/relay_router_test.go`，并新增两个 `_fork` 文件；已随 `c65564832` 提交，已计入本统计。）
（「十五」增量另改 `controller/redemption.go`、`model/redemption.go` 与对应测试，并新增
`controller/redemption_code_fork_test.go`；这些文件同样落在上面的基线统计口径内，已计入。）
（「十六」增量另改角色 / 权限相关的 19 个后端文件：`common/constants.go`、`model/main.go`、
`controller/setup.go`、`model/user.go`、`controller/user.go`、
`controller/user_management_fork.go`、`service/security_verification{,_fork}.go` 等及其测试；
并首次对 `web/` 做**页面组件级**改动——18 个前端文件按四档对齐（见「十六」与下表）。已计入本统计。）
（「十七」增量改 `service/channel_affinity.go`、`setting/operation_setting/channel_affinity_setting.go`、
`service/channel_affinity_template_test.go` 与 3 个 `web/` 文件，并新增 `service/channel_affinity_hash_fork.go` /
`service/channel_affinity_hash_fork_test.go`；该增量已先合入 `main`，已计入本统计。）
（「十八」增量另改 `go.mod` / `go.sum` / `relaykit/go.mod` / `relaykit/go.sum` / `Dockerfile`；
`go.mod` / `go.sum` 本就在统计内，`relaykit/go.mod` / `relaykit/go.sum` / `Dockerfile`
为本次新增的被改文件，已计入本统计。）
（「十九」增量改 `common/constants.go`、`common/init.go`、`service/auth_token.go`、`.env.example`、
`docker-compose.yml`、`docs/authentication.md`，并把回归用例并入上游测试文件
`common/user_session_test.go`、`service/auth_token_test.go`（标 `[FORK]`）；已计入本统计。
CR 修复补了 `ACCESS_TOKEN_TTL_MINUTES` 的上限保护与配置文档同步，并按 `AGENTS.md` 的
后端测试组织约束不再新增 `_fork_test.go`，改为扩展上游测试文件。）
（「二十四」增量改 `constant/channel.go`、13 个 adaptor、`controller/channel_upstream_update.go` /
`channel-billing.go` / `channel.go`、`relay/common/relay_utils.go`、任务插件 adaptor 与
`web/` 渠道表单，并新增 `relay/channel_base_url_fork_test.go`；已计入本统计。）
（「二十五」增量新增 2 个 `_fork` 文件（`model/ability_suppression_fork.go` 及其测试），改
6 个上游文件（`model/channel.go`、`model/ability.go`、`model/channel_cache.go`、`model/model_meta.go`、
`model/channel_plugin_credential.go`、`controller/model_management_test.go`）；上面的文件数与行数
按合入 `main` 前的分支 HEAD 统计，本增量**未重算**。）

> 统计口径：`git diff --name-status 6ef123cd5..HEAD -- . ':(exclude)fork' ':(exclude).github'`。
> 行数口径：后端 `git diff --numstat 6ef123cd5..HEAD -- '*.go' '*.sql'`，前端 `git diff --numstat 6ef123cd5..HEAD -- 'web/'`。
> 上游基线 `6ef123cd5` 之后还删了 6 个上游的 `.github/workflows/*.yml`、只留 `quay-publish.yml`，
> 那不是定制，不计入上面的文件数。134 个被改文件里有 34 个是 `web/`、10 个不是功能
> 代码：`AGENTS.md`（写明部门表只支持 PG 的既定例外）、`docs/authentication.md`、`.env.example` / `docker-compose.yml`（`ACCESS_TOKEN_TTL_MINUTES` 文档，见「十九」）、`.dockerignore`（构建期版本号白名单，见「二十三」）、`go.mod` / `go.sum`、`relaykit/go.mod` / `relaykit/go.sum`（依赖）、`Dockerfile`（基础镜像安全升级，见「十八」）。

**上游文件（merge 时唯一可能冲突的地方）**

| 文件 | 改动 | 风险 |
|---|---|---|
| `main.go` | `[FORK]` 启动预热目录快照、`SyncTopicModels` 回调重建快照；预热失败标记未加载以触发首个 tick 重试（见「十四」） | 低，纯新增调用 |
| `i18n/keys.go`、`i18n/locales/{en,zh-CN,zh-TW}.yaml` | 新增 `distributor.model_not_listed` 文案键（见「十四」） | 低 |
| `model/user.go` | 不变量辅助函数、`UpdateWithTx`/`delete` 的守卫、`LastCalledAt` / `DepartmentId` / `Phone` 字段、三条扣费写入路径、`SearchUsers` 的筛选条件、`GetSelfUserById` 选出 phone | **最高**，前四组定制都改它 |
| `controller/redemption.go` | `SearchRedemptions` 读 `code` 并改调用签名（见「十五」） | 低 |
| `model/redemption.go` | `SearchRedemptions` 加 `key = ?` 精确条件与入参归一（见「十五」） | 低 |
| `controller/user.go` | `CreateUser` 允许 root 建 root、接受部门与手机号；`ManageUser` 删两处硬拒、新增两个 action、扩写 demote 分支；`SearchUsers` 加筛选；`UpdateSelf` 接受 phone 自助改号，`buildSelfUserData` 回显 phone | **高** |
| `model/channel_cache.go` | 新增 `priorityLookupCache` 的构建与发布、`GetRandomSatisfiedChannel` 的优先级改读 `abilities.priority`；候选表构建跳过停供项（见「二十五」，6 处 `[FORK]`） | **高**，逐请求热路径 |
| `router/api-router.go` | 五处插路由：`/api/department/`、`PUT /api/user/:id/department`、`GET /api/data/departments`、`POST /api/user/batch/reset_password`、`GET /api/models/tags` | 中，定制都插在同一文件 |
| `model/ability.go` | `UpdateAbilities` 在 `DELETE` 前记下现有 abilities 行的 priority，重建时按 `group|model`（换 group 时退化到 `model`）还原，并用 `Channel.PreviousPriority` 让改渠道级 priority 生效（见「九」）；`filterAbilitiesByConstraints` 过滤停供项，让缓存关闭时的 DB 选路与缓存路径同口径（见「二十五」，4 处 `[FORK]`） | 中，8 个调用点的高频路径 |
| `model/channel.go` | `Channel` 加非持久化字段 `PreviousPriority`，`Update()` / `EditChannelByTag` 在写 `channels` 行前把旧 priority 填进去，tag 编辑带 priority 时改走重建（见「九」）；`Insert` / `Update` / `BatchInsertChannels` 给本次新增的同名上游模型写停供清单，`EditChannelByTag` 在写 `models` 的同一事务里补写（见「二十五」，10 处 `[FORK]`） | 中，渠道编辑主路径 |
| `model/model_meta.go` | `DeleteModelMetadata` 区分别名 / 原生同名：别名摘 `models`，原生同名只写停供且仍计入 `UpdatedChannels`（见「二十五」，6 处 `[FORK]`） | 中，删模型事务 |
| `model/channel_plugin_credential.go` | 定时测试重新启用渠道时恢复候选表，跳过停供项（见「二十五」，1 处 `[FORK]`） | 低，单条循环 |
| `controller/audit.go` | 审计 action 英文模板 map 加 6 项（含 `user.phone_update` 自助改号） | 低 |
| `common/rate-limit.go` | `InMemoryRateLimiter.Reset()`：清空桶状态但保留 cleanup ticker（重建新实例会让每次重置漏一个 goroutine），供限流用例之间复位（1 处 `[FORK]`，见「四」） | 低，仅新增方法 |
| `service/security_verification.go` | 新增 1 个 proof scope 常量，白名单与「要求表」各加 1 项 | 低 |
| `router/channel-router.go` | 权限路由表插入两条：`PUT /ability/priority`（`ChannelWrite`）与 `POST /test`（`ChannelSensitiveWrite`，1 处 `[FORK]`） | 低，单行 |
| `router/channel_router_test.go` | 同上两条路由的权限断言 | 低 |
| `controller/channel-test.go` | `testChannel()` 预览态 / 已保存态都不做定价校验、照实记账但 `quota` 恒为 0、错误日志脱敏，`TestChannel` 回前端前脱敏（4 处 `[FORK]`） | 中，逐模型测试热路径 |
| `controller/channel.go` | `FetchModels` 的取 key 逻辑改为调 `credentialKeyFor`（1 处 `[FORK]`） | 低，单行 |
| `constant/channel.go` | 13 个默认地址带版本段；新增 `VersionedBaseURLPrefixes` / `ChannelBaseURLVersion`（见「二十四」） | **高**，所有出网 URL 的判定表 |
| `relay/common/relay_utils.go` | 新增 `RootBaseURL`；Cloudflare 特例只留 Azure（见「二十四」） | 中，任务插件与 URL 归一化共用 |
| `relay/channel/{openai,claude,deepseek,moonshot,zhipu_4v,cohere,jina,siliconflow,mistral,xai}/adaptor.go`、`relay/channel/minimax/relay-minimax.go` | 只补端点名，主机根端点回退；13 类口径见「二十四」 | **高**，逐请求热路径 |
| `controller/channel_upstream_update.go`、`controller/channel-billing.go` | 拉模型清单只补 `/models`；账单先回退版本再拼 `/v1/dashboard` | 中 |
| `relay/channel/task/jsplugin/adaptor.go`、`credential.go` | 任务插件入口统一注入域名根 | 中，Sora/海螺/xAI 视频 |
| `service/channel.go` | `ShouldDisableChannel` 的 `channel:*` 分支改为只放行秘钥两类，配置类错误直接判否、不再落到状态码 / 关键词判据（2 处 `[FORK]`，见「十三」） | 中，自动停用的唯一判据 |
| `controller/channel_test_internal_test.go` | 补 `testChannel()` 预览态 / 已保存态用例（记账口径、`billing_exempt`、日志脱敏） | 低 |
| `service/access_token_scope.go` | proof scope → PAT scope 表新增 `admin.user.password.batch_reset` → `user:write` | 低 |
| `middleware/access_token_routes.go` | PAT 路由规则新增 `POST /api/user/batch/reset_password` → `user:write`、`GET /api/models/tags` → `model:read` | 低 |
| `model/main.go` | `migrateDB()` 开头调 goose 迁移；AutoMigrate 列表**移除** `&Department{}` | 低 |
| `model/task_cas_test.go` | 测试的 `AutoMigrate` 同样加 `&Department{}` | 低 |
| `model/user_pagination_test.go` | `SearchUsers` 签名变化，补两个参数 | 低 |
| `controller/security_enrollment_test.go` | 绑定清单加用例 | 低 |
| `model/user_authentication_test.go` | 补 `deleteUserAuthenticationData` 的用例（只清目标用户、软删行、失败传播） | 低 |
| `service/log_info_generate.go` | `AppendRelayLogAdminInfo` 加一行调用写指纹 | 低，块内独立 |
| `service/violation_fee.go` | 构建违规费日志处加一行调用写指纹 | 低 |
| `model/user.go` | `UserBase` 加 `DisplayName` / `DepartmentName` 两个值字段（快照来源） | 低 |
| `model/log.go` | `Log` 加快照列；写入路径按上下文/用户缓存填快照；列表与导出反查不到渠道时保留行内快照 | 中，写入路径多，漏一处就少一列 |
| `model/usedata.go` | `QuotaData` 加 `display_name` / `department` 并入聚合键；`quotaDataKeyParts()` 成为 10 列键的唯一定义 | 中，聚合键写错只错数据、不报错 |
| `model/user_cache.go` | `baseUserWithDepartment` 成为「用户 → 带部门名的 `UserBase`」的唯一实现，三个缓存路径共用 | 中 |
| `model/user_auth_cache.go` | 内联 Lua 多写两列（ARGV 下标必须与 `UserBase` 字段顺序对齐）；`userCacheSchemaVersion` 升 3 | **最高**，漏写一列就永远读回空串 |
| `model/redemption.go` | 兑换时抄一份兑换人用户名/显示名 | 低 |
| `model/model_meta.go` | `SearchModels` / `SearchModelsWithChannels` 加 `tag` 参数（只匹配 `tags` 列、子串）；合成行带 `tag` 时不追加、`status=disabled` 时追加（2 处 `[FORK]`）；新增 `IsModelListed`、`resolveModelMetadata` 补 `Order("id")`（见「十二」） | 中，模型列表主查询 |
| `controller/model_meta.go` | `listModelsMeta` 多一个 `tag` 透传，`GetAllModelsMeta` 恒传空串（2 处 `[FORK]`） | 低 |
| `controller/model_management_test.go` | `tag_filtering` 用例；`status=disabled` 保留合成行的断言 | 低 |
| `constant/context_key.go` | 新增 `ContextKeyUserDisplayName` / `ContextKeyUserDepartmentName` | 低 |
| `middleware/auth.go` | 鉴权通过后把身份写进上下文；错误响应迁到 `abortWithI18nMessage`（响应本地化、落库英文，见「十二」） | 低 |
| `middleware/distributor.go` | 分发后把渠道名/供应商写进上下文；`original_model` 提前写入、selectErr 走 `abortWithLogMessage` 落库、`noAvailableChannelMessage` 返回响应文案与日志英文两份（见「十二」） | 低 |
| `middleware/utils.go` | `abortWithOpenAiMessage` 拆成 `abortWithLogMessage` 分发层 + `abortWithI18nMessage`；abort 时补记错误日志（见「十二」） | 中，所有 abort 路径 |
| `middleware/task_plugin.go` | 1 处本地化 abort 迁到 `abortWithI18nMessage` | 低，单行 |
| `relaykit/types/error.go` | 删 `ErrorCodeModelNotFound`；新增 `model_not_listed` / `no_available_channel` / `get_channel_failed` / `invalid_token` / `upstream_unauthorized` / `upstream_rate_limited` 与 `SetErrorCode` / `GetUpstreamErrorCode` / `SetRecordErrorLog`（见「十二」） | 中，错误码是跨模块契约 |
| `service/channel_select.go` | `modelFailureCode` 在失败路径按 `model.IsModelRetired`（显式下架）区分未上架 / 无可用渠道 / 取渠道失败 | 中，选路失败路径 |
| `service/error.go` | `RelayErrorHandler` 拆出 `relayErrorHandlerRaw`，按上游 401/429 覆盖 `error_code`（不改 `StatusCode`） | 中，上游错误解析主路径 |
| `service/relay_error.go` | 落库 `error_code` 并另存 `upstream_error_code`；新增 `ForceRecordRelayErrorLog`（见「十二」） | 中 |
| `controller/relay.go` | 本地请求校验失败补 `RecordRelayErrorLog`；`PrepareRequestBilling` 失败走 `ForceRecordRelayErrorLog` | 中，relay 主路径 |
| `middleware/distributor_test.go`、`service/error_test.go`、`router/relay_router_test.go`、`controller/relay_error_log_test.go` | 对应测试：双语 abort、401/429 覆盖码、路由错误码、强制落库绕过抑制 | 低 |
| `service/task_billing.go` | `LogTaskConsumption` 加一行调用写指纹（任务型渠道的提交日志） | 低 |
| `relay/responses_websocket.go` | lockedContext 白名单提成包级变量 `lockedContextKeys`（行为不变，为让白名单可被测试断言） | 低 |
| `controller/token.go`、`model/token.go` | 令牌「使用方」`owner`：请求字段（指针区分未传）、128 字节校验、写库 | 低 |
| `controller/token_test.go`、`controller/admin_user_verification_test.go`、`relay/responses_websocket_test.go`、`service/task_billing_test.go` | 对应测试：owner 用例、批量重置的 proof 前置断言、白名单断言、指纹断言 | 低 |
| `web/src/i18n/locales/{en,zh,zh-TW,ja,ru,vi,fr}.json`、`web/src/i18n/static-keys.ts` | 新增错误文案的翻译键（部门、手机号、批量重置、单条优先级、令牌使用方等），`static-keys.ts` 同步白名单；另加 `System Admin` 角色标签键（见「十六」） | 低 |
| `web/src/features/usage-logs/lib/format.ts` | `AUDIT_TEMPLATES` 加 `user.phone_update`（自助改号审计，见「四」） | 低 |
| `web/src/features/profile/types.ts` | `UserProfile` 加 `phone?: string | null`，个人中心只读展示（见「四」） | 低 |
| `web/src/features/auth/secure-verification/types.ts` | `SecurityProofScope` / `VerificationOperation` 联合类型加 `admin.user.management` 及 context | 低 |
| `web/src/features/usage-logs/audit/lib/audit-details.ts` | `AUDIT_ROLE_NAMES` 加 `1000`，并把 3 处角色 allowlist 由 `[…100]` 扩成 `[…1000]`（见「十六」）；`auditFieldLabel` 加自助改号审计的 `change` / `phone_masked` 标签，并把 `change` 的 `set`/`changed`/`cleared` 渲染成可读文案（见「四」） | 低 |
| `service/channel_affinity.go` | `gjson` 分支改用 `readAffinityJSONValue`、新增 `gjson_hash` 分支、建键加带长度前缀的 `scopeValue` 段、`GetPreferredChannelByAffinity` 取 scope 并对非法/缺失作用域跳过规则（5 处 `[FORK]`，见「十七」） | 中，逐请求选路热路径 |
| `setting/operation_setting/channel_affinity_setting.go` | `ChannelAffinityKeySource.Type` 注释补 `gjson_hash`、`ChannelAffinityRule` 加 `ScopeSource` 字段（2 处 `[FORK]`，见「十七」） | 低 |
| `service/channel_affinity_template_test.go` | 三处 `buildChannelAffinityCacheKeySuffix` 调用补第 5 参 `""`（3 处 `[FORK]`，见「十七」） | 低 |
| `Dockerfile` | 基础镜像层加 `apt-get -y upgrade`，拉 bookworm 安全补丁覆盖基础镜像自带 deb 包的 CVE（`# [FORK]` 1 处，见「十八」）；编译前从 git 生成版本号写入 `common.Version`（`# [FORK]` 1 处，见「二十三」） | 低，仅构建期 |
| `.dockerignore` | 白名单仅放行 `.git/HEAD` / `refs` / `packed-refs`，其余 `.git` 元数据（含 `config` / `hooks` / `worktrees` / `objects`）全部排除，供构建期生成版本号（见「二十三」） | 低，仅构建上下文 |
| `.github/workflows/quay-publish.yml` | 发布版本由纯 UTC 日期改为 `日期-短 sha`（`git rev-parse --short=7 HEAD`），同一天的不同提交不再共用 tag（见「二十三」） | 低，只影响镜像 tag |
| `common/constants.go` | 新增 `DefaultAccessTokenTTLMinutes` 常量与 `AccessTokenTTLMinutes` 变量（2 处 `[FORK]`，见「十九」；另有角色四档等定制见「十六」） | 低 |
| `common/init.go` | `initUserSessionSettings()` 增加 `ACCESS_TOKEN_TTL_MINUTES` 读取与 7 天上限保护（2 处 `[FORK]`，见「十九」） | 低 |
| `service/auth_token.go` | 删除硬编码 `AccessTokenTTL` 常量，`IssueAccessToken` 签发有效期改用 `common.AccessTokenTTLMinutes`（1 处 `[FORK]`，见「十九」） | 低，仅签发路径 |
| `.env.example` | `USER_SESSION_*` 段后补 `ACCESS_TOKEN_TTL_MINUTES` 注释（1 处 `# [FORK]`，见「十九」） | 低，注释行 |
| `docker-compose.yml` | 环境变量注释段补 `ACCESS_TOKEN_TTL_MINUTES`（1 处 `# [FORK]`，见「十九」） | 低，注释行 |
| `docs/authentication.md` | Access Token 有效期说明改为「默认 15 分钟、可经 `ACCESS_TOKEN_TTL_MINUTES` 配置」（见「十九」；该文件早前已因登录会话定制被改） | 低 |
| `common/user_session_test.go` | 上游测试文件：新增 `TestAccessTokenTTLMinutesFromEnv`，覆盖 `ACCESS_TOKEN_TTL_MINUTES` 的正值 / 非法 / `0` / 上界 / 超上限回退（1 处 `[FORK]`，见「十九」） | 低，仅测试 |
| `service/auth_token_test.go` | 上游测试文件：新增 `TestIssueAccessTokenUsesConfiguredTTLMinutes`，锁定签发 `exp` 取自 `common.AccessTokenTTLMinutes`（1 处 `[FORK]`，见「十九」） | 低，仅测试 |
| `model/user_session.go` | `UserSession` 加 `DeviceID` 字段与普通索引（1 处 `[FORK]`，见「二十一」） | 低，AutoMigrate 加列 |
| `model/login_verification.go` | `CreateUserSessionFromLoginFlow` 进入事务前查同设备会话快照，事务内用该快照做 CAS 复用并跳过上限与新建，冲突回退新建，回传 `reused`（2 处 `[FORK]`，见「二十一」） | 中，登录发会话主路径 |
| `service/auth_session.go` | 新增带 `device_id` 的登录入口，复用优先于上限检查；旧函数转调空设备（见「二十一」） | 中，登录发会话主路径 |
| `service/login_verification.go` | 新增 `VerifyLoginCodeWithDevice` / `CompleteLoginVerificationWithDevice`，旧函数转调（见「二十一」） | 低 |
| `controller/user.go` | `LoginRequest` 加 `device_id`；按设备选择复用分支（见「二十一」，另有多 root / 部门 / 手机号定制） | 高 |
| `controller/login_verification.go` | `/api/user/login/verify`、`/api/user/login/passkey/finish` 请求体加 `device_id` 并透传（见「二十一」） | 低 |

**本仓库新增（文件名带 `_fork` 后缀，上游不可能改，merge 时不会冲突）**

| 文件 | 内容 |
|---|---|
| `model/department_fork.go` | `Department` 模型、名字归一与校验、`LockDepartmentWithTx` / `EnsureDepartmentExistsWithTx` |
| `model/user_phone_fork.go` | `GetUserPhoneFork` 读取当前号码供回显判定（`IsPhoneDuplicate` 已随唯一性一起删除） |
| `controller/user_phone_fork.go` | `normalizePhoneFork` 归一与 11 位校验（不查重）、`updateSelfPhoneFork` 写号、四条 `common.Message` 错误（`PHONE_INVALID` / `PHONE_CONFLICT` / `PHONE_RATE_LIMITED` / `PHONE_UPDATE_FAILED`）；回显先比原文再归一 |
| `migrations/postgres/20261209120000_drop_uk_users_phone.sql` | 删旧唯一索引 `uk_users_phone`（AutoMigrate 只建索引不删索引，只能显式 DROP） |
| `middleware/phone-update-rate-limit_fork.go` | 自助改号按用户 ID + IP 双桶限流（Redis 固定窗口 + 内存回退）：`TakePhoneUpdateQuota`、`ResetPhoneUpdateRateLimitForTest`；回显请求不消耗额度（见「四」） |
| `middleware/phone-update-rate-limit_fork_test.go` | 双桶限流与内存回退用例（含 `Retry-After` 断言）；不塞进上游 `rate_limit_test.go` |
| `model/goose_fork.go` | 内嵌 PG 迁移的 goose 集成：`Provider.Up()`、非 PG 库直接拒绝 |
| `migrations/embed.go` | 内嵌 `migrations/postgres/*.sql`，导出 `migrations.Postgres` |
| `migrations/postgres/20261117160000_create_department.sql` | 部门表建表迁移（仅 PG） |
| `controller/department_fork.go` | 四个 CRUD handler + `PUT /api/user/:id/department` + `isDuplicateKey` |
| `controller/department_usage_fork.go` | 部门用量聚合 handler |
| `controller/user_management_fork.go` | 编辑用户（角色 / 部门 / 手机号）的合并编辑：`phone` 可改可清空，与 `department_id` 分列写库（见「四」） |
| `controller/department_fork_test.go`、`controller/department_usage_fork_test.go`、`controller/user_department_fork_test.go`、`controller/user_multi_root_fork_test.go`、`controller/user_search_department_fork_test.go`、`controller/user_phone_fork_test.go`、`controller/user_unified_update_fork_test.go` | controller 包测试 |
| `model/department_fork_test.go`、`model/user_department_fork_test.go`、`model/user_last_called_fork_test.go`、`model/user_multi_root_fork_test.go`、`model/user_search_filter_fork_test.go`、`model/user_phone_fork_test.go` | model 包测试 |
| `service/channel_key_fingerprint_fork.go` | 上游密钥指纹计算与写入 admin_info |
| `service/channel_key_fingerprint_fork_test.go` | 指纹向量表（与 BFF 侧共用）、写入路径测试 |
| `service/channel_disable_fork_test.go` | 自动停用白名单：秘钥两类仍停用、配置五类不停用、不带 `skipRetry` 时 401 / 额度文案也不停用（fall-through 守卫）、非 `channel:*` 路径不变 |
| `service/security_verification_fork.go` | `admin.user.manage` 的 proof 校验规则 |
| `model/log_identity_snapshot_fork_test.go` | 身份快照的写入/读取侧回归（上下文、后台路径、删除后列表） |
| `model/user_cache_fork_test.go` | 缓存往返、`updateUserCache`、冷启动返回值、Redis 关闭时不查部门 |
| `model/usedata_fork_test.go` | `quota_data` 按身份快照分桶、同键累加的回归 |
| `common/random_password_fork.go` | 8 位随机账号密码：三类字符必现、Fisher–Yates 打散位置、`crypto/rand` 无偏 |
| `model/user_batch_password_fork.go` | `LockUserForBatchPasswordResetWithTx`（Unscoped 行锁，软删行也要锁得到） |
| `controller/user_batch_password_reset_fork.go` | 批量重置 handler + 事务体 `resetBatchPasswordsInTx`（锁内二次授权在那里） |
| `service/security_verification_batch_password_fork.go` | proof context 定义、id 集合校验（≤100、升序、不许重复） |
| `model/channel_priority_cache_fork.go` | 优先级查询表 `priorityLookup`、`buildPriorityLookup`、`priorityOf`、`effectivePriority` |
| `model/channel_priority_fork.go` | 单条优先级写接口：1–999 校验、两条 `common.Message` 错误、`UpdateAbilityPriority` |
| `controller/channel_priority_fork.go` | `PUT /api/channel/ability/priority` handler，写后 `InitChannelCache()` |
| `model/channel_ability_fork.go` | 增删单条供应关系：以 `channels.models` 为权威写列、同步 `model_mapping`、重建 abilities；关系已存在时幂等成功并清停供 |
| `model/ability_suppression_fork.go` | 停供清单读写（`other_info.suppressed_models`）：`SuppressModelTx` / `RestoreModelTx` / `suppressedSetOf` / `isModelSuppressed`，以及「新增同名模型就写停供」的三个入口（建渠道 / 编辑渠道 / 直接写 `models` 的写路径）（见「二十五」） |
| `controller/channel_ability_fork.go` | `POST` / `DELETE /api/channel/ability` handler，写后 `InitChannelCache()` |
| `model/channel_ability_fork_test.go`、`controller/channel_ability_fork_test.go` | 增删关系、映射同步、重复新增幂等、写后可选路 |
| `model/ability_suppression_fork_test.go` | 停供清单：形态矩阵（对象 / 数组 / 标量 / 非法 JSON）、写读幂等、`other_info` 保留与脏值、缓存路径与 DB 路径的选路过滤、删平台模型、建/改渠道与按 tag 批量改模型清单的写入口（见「二十五」） |
| `controller/channel_test_fork.go` | `POST /api/channel/test` handler：按凭据构造临时渠道、复用 `testChannel()`、错误脱敏 |
| `controller/channel_test_fork_test.go` | handler 级用例：入参 400、空秘钥放行、上游失败不回 HTTP 错、密钥不回显、多行 key 口径、`endpoint_type`/`stream` 透传 |
| `controller/user_batch_password_reset_fork_test.go` | controller 包测试（含锁内二次授权与整批回滚） |
| `model/channel_priority_cache_fork_test.go` | 选路基线、查询表、逐渠道回退、缓存开关一致性、`UpdateAbilities` 保留优先级、改渠道级 priority / tag 编辑（含只带 priority）/ 换 group 四条回归 |
| `model/channel_priority_fork_test.go` | `UpdateAbilityPriority` 只改目标行、范围校验、缓存版本推进 |
| `controller/channel_priority_fork_test.go` | 端点用例（含缺省 group、错误码、写后立即生效） |
| `model/model_tag_fork.go` | `ListModelTags`：拉 `tags` 列拆开去重（小写比较、保留原样大小写）、码点序、默认上限 50 |
| `controller/model_tag_fork.go` | `GET /api/models/tags` handler |
| `controller/model_tag_fork_test.go` | 去重排序、`keyword` 按单个标签收窄（不是整格）、`limit` 与缺省 |
| `middleware/utils_fork_test.go` | abort 落库回归：`abortWithOpenAiMessage` / `abortWithI18nMessage` 的响应与落库文本、`userId==0` 与 429 不落库、带显式码的 5xx 仍落库（见「十二」） |
| `model/model_meta_fork_test.go` | `IsModelListed` 目录优先级（exact 优先、disabled、同名多行 tie-break 稳定）与无库时不报错（见「十二」） |
| `model/model_listing_cache_fork.go` | 目录内存快照：`listed`/`retired` 映射、`InitModelListingCache`、`IsModelRetiredCached` / `IsModelListedCached`（见「十四」） |
| `model/model_listing_cache_fork_test.go` | 快照重建、与库查询优先级一致、未就绪回退库查询（见「十四」） |
| `service/channel_affinity_hash_fork.go` | `gjson_hash` 取值：`readAffinityJSONValue`（与 gjson 共用）、`deriveAffinityKey`（首条 system+user 签名哈希，`path` 可指定消息数组）、`contentSignatureAt`（只取命中那条的 content）、`contentSignature`（多模态只取 type 占位）、`truncateSignature`（见「十七」） |
| `service/channel_affinity_hash_fork_test.go` | `gjson_hash` 语义（稳定/区分对话/同 user 不同 system/部分消息/空 content 跳过/无消息/图片 URL 变化/自定义 path/超大盘）与 `scope_source`（键格式与长度前缀、playground 不用 token_id）（见「十七」） |
| `model/user_session_device_fork.go` | 同用户同设备会话查找与复用（DB + 事务内），含缓存刷新（见「二十一」） |
| `model/user_session_device_fork_test.go` | 二次验证登录流程复用旧行、跳过上限与新建；SQLite / PostgreSQL / MySQL 升级路径（加列、索引、幂等、存量行、复用写入）（见「二十一」） |
| `service/auth_session_device_fork_test.go` | 同设备复用、轮换凭证、更新登录方式、复用跳过上限、不同设备仍受限、旧入口仍每次新建（见「二十一」） |
（另有 12 个上游文件被改签名、补迁移或补测试，已并入上表。）上游若在这些路径放了同名文件，
git 会报 `add/add` 冲突——这是唯一需要留意的情形。

`model/user.go` 里有一段 `User` 结构体的整段对齐格式化 diff（加字段导致列宽变化），属噪声，
不影响行为，但会让该文件的 diff 看起来比实际改动大。

## 标记约定

每处改动或紧邻的一组改动上方（只标改动块，不给整个函数加标记）：

```go
// [FORK] <一句话说明为什么这块和上游不同>
```

**Go**：当前共 456 处、143 个文件（`grep` 实测；含「十二」～「二十五」；口径见文末 `grep`）：

| 文件 | 处数 |
|---|---|
| `controller/user.go` | 28 |
| `model/user.go` | 22 |
| `model/role_migration_fork_test.go` | 15 |
| `model/user_session_device_fork_test.go` | 14 |
| `model/channel_priority_cache_fork_test.go` | 13 |
| `service/security_verification.go` | 9 |
| `model/channel_ability_fork.go` | 12 |
| `relaykit/types/error.go` | 7 |
| `model/channel_ability_fork_test.go` | 13 |
| `main.go` | 7 |
| `router/api-router.go` | 6 |
| `model/user_last_called_fork_test.go` | 6 |
| `model/department_fork.go` | 6 |
| `controller/department_fork.go` | 6 |
| `service/channel_affinity.go` | 5 |
| `service/auth_session_device_fork_test.go` | 5 |
| `service/auth_session.go` | 5 |
| `model/user_auth_cache.go` | 5 |
| `model/usedata.go` | 5 |
| `model/channel_priority_cache_fork.go` | 5 |
| `model/channel_cache.go` | 6 |
| `model/channel.go` | 8 |
| `middleware/distributor.go` | 5 |
| `controller/channel-test.go` | 5 |
| `model/user_cache.go` | 4 |
| `model/role_migration_fork.go` | 4 |
| `model/model_meta.go` | 6 |
| `model/log.go` | 4 |
| `model/channel_priority_fork.go` | 4 |
| `controller/user_unified_update_fork_test.go` | 4 |
| `relay/channel/task/jsplugin/adaptor.go` | 4 |
| `controller/model_meta.go` | 4 |
| `model/ability_suppression_fork.go` | 8 |
| `model/ability_suppression_fork_test.go` | 5 |
| `controller/channel_ability_fork.go` | 4 |
| `constant/context_key.go` | 4 |
| `common/constants.go` | 4 |
| `service/security_verification_fork.go` | 3 |
| `service/relay_error.go` | 3 |
| `service/login_verification.go` | 3 |
| `service/channel_select.go` | 3 |
| `service/channel_affinity_template_test.go` | 3 |
| `router/channel-router.go` | 3 |
| `model/redemption.go` | 3 |
| `model/login_verification.go` | 3 |
| `model/ability.go` | 4 |
| `middleware/access_token_routes.go` | 3 |
| `controller/user_multi_root_fork_test.go` | 3 |
| `controller/token_test.go` | 3 |
| `controller/audit.go` | 3 |
| `controller/login_verification.go` | 3 |
| `controller/channel.go` | 7 |
| `controller/setup.go` | 3 |
| `controller/user_management_fork.go` | 3 |
| `controller/channel_test_internal_test.go` | 5 |
| `constant/channel.go` | 3 |
| `controller/ratio_sync.go` | 3 |
| `common/init.go`、`controller/auth_flow_test.go`、`controller/channel_ability_fork_test.go`、`controller/channel_create_test.go`、`controller/channel_priority_fork.go`、`controller/channel_priority_fork_test.go`、`controller/model_tag_fork_test.go`、`controller/passkey.go`、`controller/pricing.go`、`controller/relay.go`、`controller/setup_fork_test.go`、`controller/token.go`、`middleware/auth.go`、`middleware/utils.go`、`model/channel_priority_fork_test.go`、`model/department_fork_test.go`、`model/user_session_device_fork.go`、`relay/common/relay_utils.go`、`service/channel.go`、`service/channel_affinity_hash_fork.go`、`service/channel_affinity_hash_fork_test.go`、`service/channel_key_fingerprint_fork.go` | 各 2 |
| `common/random_password_fork.go`、`common/rate-limit.go`、`common/user_session_test.go`、`controller/channel-billing.go`、`controller/channel_test_fork.go`、`controller/channel_upstream_update.go`、`controller/channel_upstream_update_test.go`、`controller/department_usage_fork.go`、`controller/model.go`、`controller/model_list_test.go`、`controller/model_tag_fork.go`、`controller/redemption.go`、`controller/redemption_code_fork_test.go`、`controller/security_enrollment_test.go`、`controller/user_batch_password_reset_fork.go`、`i18n/keys.go`、`middleware/phone-update-rate-limit_fork.go`、`migrations/embed.go`、`model/audit_log.go`、`model/goose_fork.go`、`model/main.go`、`model/model_listing_cache_fork.go`、`model/model_tag_fork.go`、`model/redemption_test.go`、`model/system_sync_task.go`、`model/user_batch_password_fork.go`、`model/user_department_fork_test.go`、`model/user_phone_fork.go`、`model/user_quota_adjustment.go`、`model/user_session.go`、`relay/channel/claude/adaptor.go`、`relay/channel/cohere/adaptor.go`、`relay/channel/deepseek/adaptor.go`、`relay/channel/jina/adaptor.go`、`relay/channel/minimax/adaptor_test.go`、`relay/channel/minimax/relay-minimax.go`、`relay/channel/mistral/adaptor.go`、`relay/channel/moonshot/adaptor.go`、`relay/channel/moonshot/adaptor_test.go`、`relay/channel/openai/adaptor.go`、`relay/channel/siliconflow/adaptor.go`、`relay/channel/task/jsplugin/credential.go`、`relay/channel/xai/adaptor.go`、`relay/channel/zhipu_4v/adaptor.go`、`relay/channel_base_url_fork_test.go`、`relay/chat_completions_via_responses_test.go`、`relay/helper/price.go`、`relay/responses_websocket.go`、`router/provider_plugin_relay_test.go`、`router/relay_router_test.go`、`service/access_token_scope.go`、`service/auth_token.go`、`service/auth_token_test.go`、`service/channel_disable_fork_test.go`、`service/error.go`、`service/log_info_generate.go`、`service/security_verification_batch_password_fork.go`、`service/task_billing.go`、`service/user_notify.go`、`service/violation_fee.go`、`setting/operation_setting/channel_affinity_setting.go` | 各 1 |

```bash
grep -rn "\[FORK\]" --include="*.go" .
```

**web/（前端）**：当前共 32 处、22 个文件。上游 `web/` 原本一处标记都没有（本 fork 早先只改 i18n
与类型联合，未标），自「十六」角色四档对齐起才首次给页面组件加标记，故单独统计：

| 文件 | 处数 |
|---|---|
| `features/usage-logs/audit/lib/audit-details.ts` | 6 |
| `lib/roles.ts`、`features/users/constants.ts`、`i18n/static-keys.ts`、`features/users/components/data-table-row-actions.tsx`、`features/channels/components/drawers/channel-mutate-drawer.tsx` | 各 2 |
| `lib/admin-permissions.ts`、`components/profile-dropdown.tsx`、`features/users/components/users-mutate-drawer.tsx`、`features/channels/index.tsx`、`features/model-pricing/api.ts`、`features/profile/types.ts`、`features/profile/components/profile-header.tsx`、`features/system-info/hooks/use-node-sync.ts`、`features/system-settings/request-policies/related-policy-link.tsx`、`features/usage-logs/audit/__tests__/details.test.tsx`、`features/usage-logs/components/usage-logs-provider.tsx`、`features/usage-logs/lib/format.ts`、`routes/_authenticated/{system-info,request-processing,task-plugins}/index.tsx`、`routes/_authenticated/system-settings/route.tsx` | 各 1 |

```bash
grep -rn "\[FORK\]" --include="*.ts" --include="*.tsx" web/src
```

`model/main.go` 里 `migrateDB()` 那一行、`model/user_pagination_test.go`、`model/task_cas_test.go`
的改动没有全部加标记——它们是机械连带（先跑 goose、签名要跟着改），单看那一行就能看懂，
加标记反而增加 merge 冲突面。判断是否漏改时，用上表的文件清单核对，不要只看 grep 结果。

**新增文件放哪**：`UpdateUserDepartment` 曾经写在 `controller/user.go`（上游文件）里，后来搬到
`controller/department_fork.go`。它是纯新增 handler，同包就能拿到 `canManageTargetRole` 与
`recordManageAuditFor`，留在 `_fork` 文件里能让 `user.go` 这个冲突最高的文件少一段。

## 上游升级

### 首次配置 upstream

```bash
git remote add upstream https://github.com/QuantumNous/new-api.git
```

### 常规升级

```bash
git fetch upstream main --no-tags
git checkout -b upgrade/<日期或上游提交号>
git merge upstream/main
mkdir -p web/dist && touch web/dist/index.html   # 根包 //go:embed web/dist，见「验证」
make test
```

merge 无冲突时直接进验证。有冲突时按下面的原则处理。

### 冲突处理原则

按概率降序：`model/user.go` → `controller/user.go` 的 `ManageUser` switch → `router/api-router.go`
→ `SearchUsers`/`GetAllUsers`（部门筛选改了查询构造）→ 白名单与审计 map。

- **先接受上游版本，再按 `// [FORK]` 逐块重落。** 不要保留整段旧代码试图「合并语义」。
- 守卫**永远**在事务内、永远在写之前，不因上游重构挪到控制器。
- `adminUserManageActions` 是白名单，上游新增 action 时**取并集**。
- 部门相关的手写 SQL（删除计数、用量聚合）都写 `department`（单数），
  `Department.TableName()` 必须保持单数，否则上游若改动默认命名策略会静默错表。
- 删部门与改归属的部门行锁（`model.LockDepartmentWithTx`）不能省。部门有意不加外键，
  这把锁是唯一挡住「孤儿归属」的东西；上游若改 `lockForUpdate`，两处调用点要一起验证
  （`TestLockDepartmentWithTxEmitsRowLock` 会直接变红）。
- `SearchUsers` 的参数列表是定制扩展过的。上游若重构它（例如换成 options 结构体），
  跟着上游的新签名走，把 `departmentID`/`username`/`displayName` 作为新字段塞进去，不要保留旧签名。
- `model/user.go` 里 `User` 结构体的对齐格式差异：只保留字段新增，不要为消掉格式 diff 去重排上游字段。
- **上游若开始用 goose 或其它迁移工具**：不要直接采纳。本 fork 的 goose 接线
  （`model/goose_fork.go` 与 `migrations/`）与 `goose_db_version` 表必须与上游方案共存或合并，
  否则同一次启动会建两套版本表。先确认上游的版本表名与方言，再决定是并进去还是改本 fork 的路径。
- **`model/main.go` 的 AutoMigrate 列表**：上游新增模型时正常取并集，但**不要**把
  `&Department{}` 加回去——部门表归 goose 管，两套机制同时管一张表会导致每次重启都尝试改列。

### 验证

用仓库自带的入口（`.github/workflows/ci.yml` 已在 fork 中删除，只保留 `quay-publish.yml`，
所以 CI 不再跑测试，下面的命令靠本地 / 人工执行）：

```bash
mkdir -p web/dist && touch web/dist/index.html   # 根包 //go:embed web/dist，见下
go vet ./... && go build ./...                   # 根模块
(cd relaykit && go vet ./... && go build ./...)  # 子模块各自独立可编译
(cd tokenkit && go vet ./... && go build ./...)
make test                                        # 根模块 + relaykit + tokenkit 全部包
gofmt -l controller model service middleware     # CI 不查格式，本地补一刀
```

`make test` 覆盖所有包，包括 `middleware/`、`router/` 与两个子模块；这比只测
`model`/`controller`/`service` 三个包更严。

两点必须知道：

- **`web/dist` 先占位。** `main.go` 用 `//go:embed web/dist` 硬编前端产物，而该目录在
  `.gitignore` 里、只在 Dockerfile 第一阶段构建前端后才存在。不占位时 `go build ./...` 必然失败，
  这不是代码问题。`make test` 会自己跳过根包，所以只跑测试可以不占位。
- **本机需要 Go 1.26.10**（见 `go.mod`）。没装的话要么 `brew install go`，要么把仓库挂进
  `golang:1.26.10-alpine` 容器里跑上面这几条——注意 Docker 内存低于 4G 时 `go build ./...`
  容易被 OOM kill，`signal: killed` 就是这个原因，不是编译错误。

仅编译通过不算升级成功——下面「测试覆盖不到」那六项仍需人工验证。

### 并发用例（可选，需要 Postgres）

`TestConcurrentRevokeLeavesOneEnabledRoot` 在默认校验里 FAIL/SKIP（未设 `TEST_POSTGRES_DSN`），
因此最核心的不变量「至少留一个启用的 root」缺少自动化覆盖。要真跑它：

```bash
docker run --rm \
  -v /绝对路径/new-api:/src -v newapi-gomod:/go/pkg/mod -w /src \
  -e GOWORK=off -e GOPROXY=https://goproxy.cn,direct \
  -e TEST_POSTGRES_DSN='postgres://user:pass@host:5432/newapi_test?sslmode=disable' \
  golang:1.26.10-alpine \
  go test ./model/ -run TestConcurrentRevokeLeavesOneEnabledRoot -count=1 -v
```

> **DSN 必须指向独占的测试库，且库名必须含 `test`。** 该用例会 `DROP TABLE users` 再重建；
> 库名不含 `test` 时直接 FAIL 而不是照跑，防止误连共享实例清空账号。用例内部还会临时把主库
> 类型切换为 PostgreSQL，否则 `lockForUpdate` 在 SQLite 下不会发 `FOR UPDATE`。

### 构建镜像

仓库根的 `Dockerfile` 就是生产镜像的定义（第一阶段 bun 构建 `web/dist`，第二阶段编 Go），
直接 `docker build` 即可：

```bash
cd <源码目录>
docker build -t new-api:$(date +%Y%m%d)-$(git rev-parse --short HEAD) .
```

tag 用 `<构建日期>-<HEAD 短号>`，一眼看出镜像来自哪天哪个提交。构建时间包含一次
`bun install` 加前端构建，不能跳过。

> 源码里七组定制（多 root、最近调用、部门、手机号、上游密钥指纹、批量重置密码、供应关系优先级）
> 恒在，tag 不编码定制组，也不跟随上游版本号。
> 工作区有未提交改动时 tag 只反映 HEAD，不反映改动，别用它反推镜像内容。

国内网络通常拉不到 registry 与 Go proxy，用 `--build-arg` 显式传代理，**不要**指望 shell 里的
`HTTPS_PROXY` 自动生效：

```bash
docker build \
  --build-arg HTTP_PROXY=http://<容器可达的宿主机 IP>:<端口> \
  --build-arg HTTPS_PROXY=http://<容器可达的宿主机 IP>:<端口> \
  -t new-api:$(date +%Y%m%d)-$(git rev-parse --short HEAD) .
```

宿主机上的 `127.0.0.1:xxxx` 进了容器指向容器自身，传进去等于没配。要填**容器可达**的地址
（colima 下一般是宿主内网 IP）。

> **tag 是构建时的快照，不代表源码基线是上游某个版本。** 上线前必须跑完整回归。
> 本 fork 的基线提交是 `6ef123cd5`。

> **新增查询参数必须重建镜像**：`code` 这类筛选只存在于上游二进制里，只改前端而不重建镜像
> 不会报错，而是「筛了没筛」返回整页（见「定制清单 · 十五」）。

## 新增接口能力

- `POST /api/token/` 成功时 `data` 多了 `{"id": <新令牌 id>, "key": "<48 位明文>"}`（上游只回
  `success`/`message`）。`key` 是裸值、不带 `sk-`，与 `POST /api/token/:id/key` 同口径；
  **只有浏览器会话、legacy 令牌或带 `api_key:reveal` 的访问令牌能拿到 `key`**，仅有 `api_key:write`
  的 scoped 令牌只拿到 `id`；失败路径不带 `data`。响应带 `Cache-Control: no-store`。该路由仍未加
  `CriticalRateLimit`，原因见「定制清单 · 二十」的「已知取舍」。
- `POST /api/user/login`、`POST /api/user/login/verify`、`POST /api/user/login/passkey/finish`、
  `POST /api/user/passkey/login/finish` 的请求体多接受可选 `device_id`（≤64 字符，服务端去首尾空白后
  截断）。同用户同设备命中未过期活跃会话时复用该会话（同 `sid`）并轮换 refresh 凭证，不再新增会话、
  不占活跃/签发配额；不传或空值行为与上游一致（每次登录新建）。见「定制清单 · 二十一」。
- `POST /api/user/manage` 的 `action` 多了 `grant_root`、`revoke_root`。请求体形如
  `{"id": <目标用户 id>, "action": "grant_root"}`，需带 `X-Security-Proof`
  （scope `admin.user.manage`，context `{"user_id", "action"}`）。
- `GET /api/user/`、`GET /api/user/search`、`GET /api/user/:id` 的响应里 `User` 多了
  `last_called_at`（秒级 Unix 时间，`0` 表示从未调用）与 `department_id`（`null` 表示未分配）。
- `GET /api/user/search` 多了三个精确筛选参数：`department_id`、`username`、`display_name`。
  非法 `department_id` 显式报错而不是静默忽略。注意响应是 **HTTP 200 + `success: false`**
  （`common.ApiErrorT` → `common.ApiError` 固定 200，与上游所有控制台错误一致），
  调用方要按 `success` 判成败，不能按 4xx 判。
- `POST /api/user/` 接受 `department_id`，并在响应 `data.id` 里回传新用户 id。
- `GET|POST|PUT /api/department/`、`DELETE /api/department/:id`：部门字典读写。
- `PUT /api/user/:id/department`：改单个用户的部门归属，请求体 `{"department_id": <id>}`，
  传 `null` 表示清空；**不带该字段返回 `Invalid parameters`**，不会被当成清空。
- `GET /api/data/departments?start_timestamp=&end_timestamp=`：部门用量聚合，
  返回 `members`/`keys`/`calls`/`tokens`/`quota`。
- `POST /api/user/batch/reset_password`：批量重置密码，body 是 `ids` 数组（≤100、不许重复），
  需带 `X-Security-Proof`（scope `admin.user.password.batch_reset`，context 的 `user_ids`
  必须是升序去重后的完整 id 列表）。全或无：任一目标不可重置则整批回滚、不返回任何密码；
  成功时逐条返回 `id`/`username`/`display_name`/`email`/`password`，顺序与请求一致。
  **明文密码只在这一响应里出现一次**，请求不幂等，响应丢了只能重新签 proof 重来。
- `PUT /api/channel/ability/priority`：按供应关系设优先级。body
  `{"model": "...", "channel_id": <id>, "priority": 1..999, "group": "default"}`，`group` 可缺省。
  只改 `(group, model, channel_id)` 这一条 abilities 行，不写 `channels`；返回
  `{"model", "channel_id", "priority"}`。权限 `ChannelWrite`。`priority` 越界 → 400
  （`Priority must be between 1 and 999`），目标行不存在 → 404（`The supply relation does not exist`）。
  写后立即刷新路由缓存，不需等 3 秒 sync。
- `POST /api/channel/priority/reorder` 仍按渠道级全量重排（`channels.priority` + 该渠道全部 abilities
  行），与上面这条的语义区别见「定制清单 · 九、供应关系优先级」。
- `POST /api/channel/ability`：新增一条供应关系。body
  `{"model": "...", "channel_id": <id>, "group"?: "default", "upstream_model"?: "...", "priority"?: 1..999}`。
  `upstream_model` 与 `model` 不同时写成 `channels.model_mapping`，`priority` 缺省为 1。
  已存在同一 `(group, model, channel_id)` 时**幂等 200**（不覆盖已有 priority，见「九」）；
  渠道不存在 → 404；`(group, model, channel)` 重建后仍无行 → 404。响应
  `{"model", "channel_id", "upstream_model", "priority"}` 回显的是**库里实际生效的值**。
- `DELETE /api/channel/ability`：删除一条供应关系。body `{"model": "...", "channel_id": <id>, "group"?: ...}`。
  从 `channels.models` 摘掉模型名、清掉对应映射并重建 abilities；行不存在 → 404。
  两者权限均为 `ChannelWrite`，写后立即刷新路由缓存。

- `GET /api/models/search` 多了 `tag` 参数：只按 `tags` 列筛（子串匹配，`%`/`_` 未转义），
  与 `keyword` 互不替代，可同时用。同时带 `tag` 时不返回合成行（`include_channel_models=true`
  下）；`status=disabled` 时返回合成行（列表页「未上架」），见「定制清单 · 十」。权限 `model:read`。
- `GET /api/models/tags?keyword=&limit=`：标签字典，返回去重后按码点排序的标签全集，`limit`
  缺省 50，`keyword` 按「单个标签含该词」收窄（不是整格匹配）。权限 `model:read`，
  见「定制清单 · 十一」。
- 日志行（`GET /api/log/`、`/api/log/export`）多了快照字段 `display_name`、`department`、
  `channel_name`、`channel_tag`、`token_owner`。**筛选参数没变**：`LogFilter` 没有按显示名/渠道名
  筛选的能力，这些列只用于展示。
- `GET /api/redemption/search` 多了 `code` 参数：按 `redemptions.key` **精确**匹配
  （去首尾空格、转小写），与 `keyword`（`id` / `name` 前缀）和 `status` 取交集。
  不是模糊匹配，传前缀、子串或带空格的半截码都查不到；见「定制清单 · 十五」。

调用约定：`grant_root` 与 `revoke_root` 都**仅系统管理员(1000)可调**——严格越级下 `100` 与
`1000` 同档互不操作，`100` 两者都调不动；`grant_root` 目标须低于 `100`、`revoke_root` 目标须
恰为 `100`，两者都要求目标用户存在且状态合法。部门的写操作与改归属都受 `canManageTargetRole`
约束（同级或更高角色的账号不可操作）。

## 测试覆盖不到的六点

自动化测试覆盖了不变量、写路径与接口行为，但以下六项只能人工验证：

1. **`revoke_root` 的 Casbin override 清理**：现有测试无法区分「走了 `demote` 分支」与「走了
   `else` 分支」，两条都会把 role 写成 1。唯一手段是在 Postgres 上直接查 `casbin_rule`
   （目标用户先 `SetUserPermissions`，撤销后应无 override）。
2. **`last_called_at` 的端到端可见性**：需要真实扣费后查库，确认时间戳是秒级真实时刻，
   且管理员充值、退款不会刷新它。
3. **部门用量聚合的数字正确性**：测试用的是造出来的 `quota_data`/`tokens` 行，能验证 CTE 结构与
   零成员部门不丢失，但真实库里「一个用户多把秘钥」「跨部门迁移后历史流水仍记在旧账上」等
   形态要拿生产数据抽样核对。特别地，`keys` 只统计成员**当前**拥有的有效秘钥数。
4. **前端渲染**：本 fork 对 `web/` 只改了 i18n 语言包、`static-keys.ts` 白名单、scope 联合类型，
   以及「十六」的角色四档展示对齐；没有为本 fork 新增的管理字段（部门、手机号、使用方快照等）接线。
   若在自己前端展示这些字段/接口，属另一侧的验证。
5. **goose 迁移只有 PG 一份，且需要真实 PG 才能验证。** `TestForkMigrationsOnPostgres`
   验证建表、唯一索引、重复执行幂等，但它要求 `TEST_POSTGRES_DSN`，没配时 SKIP——
   **SKIP 不等于通过**。上线前必须对真实 PG 跑一次，覆盖「空库启动」与「已有 department 表
   （旧版 AutoMigrate 建的）启动」两种形态，并确认 `goose_db_version` 里记下了版本、
   `\d department` 与旧表结构一致。
6. **批量重置回滚后的 Redis fence 残留。** `IncrementUserAuthVersionWithTx` 在写库之前就发布了
   pending fence，事务回滚后它只能等 TTL（`userAuthFenceTTLSeconds`，约 120 秒）过期；这期间
   已处理过的用户读写路径返回 `ErrUserAuthCachePending`，登录与刷新暂时失败。测试库不启 Redis，
   该窗口没有自动化覆盖。要验证得在真实 Redis 上让一次批量重置中途失败，观察 fence TTL 与
   恢复时间。

## 已知限制（有意不修）

| 现象 | 说明 |
|---|---|
| `grant_root` 会吊销目标会话 | role 变更走 `UpdateWithTx` 的 `authChanged` 分支，递增 auth version → `Update` 调 `RevokeAllUserSessions`。上游 `promote` 走同一路径，所以升权也会踢下线；目标用户需要重新登录。降权同理，且即时生效（鉴权读实时角色）。 |
| 渠道测试无登录态时取内置账号当测试用户 | `resolveChannelTestUserID` 按 `role DESC, id` 稳定取档位最高者（有 `1000` 取 `1000`，否则取 `100`），不再是「不确定取哪一个」；仅在未带用户上下文的手动/定时测试里作记账身份。 |
| 渠道通知默认发给所有未显式配置的 root | 多 root 后收件人变多，行为可接受。 |
| 关闭 Redis 的部署写不出部门快照 | 部门名只能从鉴权缓存带下来；`RedisEnabled=false` 时 `GetUserCache` 直接返回 `ToBaseUser()`（否则每个请求都要多查一次字典表），因此 `logs.department` / `quota_data.department` 恒为空。显示名不受影响。生产多节点部署必须开 Redis。 |
| 已存在的 ClickHouse 日志库升级后缺快照列 | 见「数据库」→「独立日志库（ClickHouse）不在本部署范围内」：建表语句已补列保证代码自洽，但不做老库自动补列。 |
| 部门用量聚合仍按当前归属算 | `GET /api/data/departments` 用 `users.department_id` 实时聚合（且 `deleted_at IS NULL`），用户转部门后历史用量跟着走，删掉的用户不计入。`quota_data.department` 快照已写入但尚未被该接口使用。 |
| `CountEnabledRootUsers` 生产代码里没有调用点 | 守卫走的是加锁路径。该函数留给排查与测试用。 |
| 新建用户的默认侧边栏配置不含 admin 区，事后 `grant_root` 不重算 | 只影响上游自带控制台；本 fork 的 `web/` 改动只涉及 i18n、类型联合与角色四档展示对齐，未动侧边栏生成逻辑（`use-sidebar-view.ts` 的 `role >= item.requiredRole` 本就兼容 `1000`）。 |
| 模型标签筛是子串匹配、且 PG 上区分大小写 | `tag=视觉` 会连 `视觉理解` 一起筛出来；`tag=%` 等价于「`tags` 非空」（`%`/`_` 未转义）。改成逗号边界匹配又要处理库里 `a, b` 这类带空格的写入，代价大于收益；候选下拉（`GET /api/models/tags`）给的是精确标签，点选不会误中，手打才会。 |
| 极端情况下仍可能被人工操作清空系统管理员（手工 SQL、迁移脚本） | 事故兜底：把可信账号 `UPDATE users SET role=1000, status=1`；或删除 setups 记录并重启走初始化——前提是库里已无任何「管理员及以上」（`role>=10`）账号，否则 `PostSetup` 的守卫会拒绝（普通成员不算「已初始化」，因此不会挡住这条恢复路径）。**仅事故时人工执行，不可当控制手段。** |

## 许可证与合规

上游是 **AGPLv3**（`LICENSE`），并启用了 §7 附加条款（`NOTICE`）：修改版必须保留署名
`Frontend design and development by New API contributors.`，并在界面显著位置保留指向
<https://github.com/QuantumNous/new-api> 的可见链接。本 fork 未改动这些标识。

AGPLv3 的网络条款意味着：通过网络向用户提供服务时，有义务提供**修改后的完整源码**。因此
本 fork 不能私有，必须可获取。若不愿承担该义务，上游的商业授权联系人是 `support@quantumnous.com`。

**状态：需法务确认，上线前必须落定。**
