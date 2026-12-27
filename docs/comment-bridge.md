# 飞书评论桥接部署说明

`shadowbrain-comment-bridge` 默认把新评论推送到指定飞书群（可含外部成员）。只有授权成员直接引用应用机器人的原通知并发送文本，才会向对应平台公开回复。YouTube 继续使用 `💬 新评论` 文本通知，也可单独改用只推送通知的自定义 Webhook 机器人。

B站评论使用[飞书卡片 2.0](https://open.feishu.cn/document/feishu-cards/card-json-v2-structure)，需要飞书 7.20 或更高版本。会话预览和卡片开头都优先显示本次留言。超过 100 字或三行的评论先显示短预览，展开「评论原文」可查看保留换行的内容。超出整条通知长度限制的部分以省略号标记。作者行只在 B站明确标识时显示 `⚡充电会员`。点视频标题可打开视频。展开详情不会发送回复或执行表情操作。

## 边界与前提

- 仅运行一个实例。桥接使用单实例 SQLite 和 runlock；同一数据库不得同时启动两个 `run`。
- 首次运行只建立当前评论基线，**不补发历史评论**。
- YouTube 使用官方 [YouTube Data API `commentThreads.list`](https://developers.google.com/youtube/v3/docs/commentThreads/list) 轮询，并用官方 [`comments.insert`](https://developers.google.com/youtube/v3/docs/comments/insert) 回复。官方 [Comments resource](https://developers.google.com/youtube/v3/docs/comments) 没有评论点赞写接口：对 YouTube 通知添加飞书 👍 时，服务不会调用 YouTube API，而会由机器人引用原通知回复一次，提示打开评论直达链接手动点赞。
- ChatFuse 仅覆盖 B 站 / YouTube 直播聊天读取，不能用于普通视频评论写入；其 `youtube.readonly` refresh token 不能复用。
- B 站实验功能调用非官方 Web 接口（`/x/v2/reply/up/fulllist`、`/x/v2/reply/add` 与评论点赞接口）。它不是官方、稳定或已确认合规的接口；默认关闭，使用前自行确认账号、条款和风险。点赞会使用当前 Cookie 对对应评论发起不可撤销的外部写入。
- 不要把 app secret、Google client JSON、refresh token 或 B 站 Cookie 放入 dotenv、Git、聊天记录或命令行参数。二维码会公开发送到配置的群，这是本项目明确选择的群内协作方式；不要把二维码转发到群外。

## 构建与文件权限

```bash
go build -o shadowbrain-comment-bridge ./cmd/shadowbrain-comment-bridge
mkdir -p -m 700 ./secrets
touch ./secrets/feishu-app-secret
chmod 600 ./secrets/feishu-app-secret
# 用本机受控编辑器把飞书 App Secret 写入上面的文件；不要粘到 shell 命令中。
```

`SHADOWBRAIN_FEISHU_APP_SECRET_FILE`、`SHADOWBRAIN_YOUTUBE_CLIENT_FILE`、`SHADOWBRAIN_YOUTUBE_TOKEN_FILE` 和 `SHADOWBRAIN_BILIBILI_CREDENTIAL_FILE` 都应指向当前用户拥有的普通文件；secret、client JSON、token、Cookie 文件均设为 `0600`。例如：

```bash
chmod 600 ./secrets/feishu-app-secret ./secrets/youtube-client.json ./secrets/youtube-token.json
chmod 600 ./bilibili-auth/credential.json
```

## 飞书内部应用机器人

B站及需要双向引用回复的通知必须使用**自建内部应用的应用机器人**。YouTube 单向分流使用下节的自定义 Webhook，不影响原应用机器人。

1. 在飞书开放平台创建自建应用，添加并启用“机器人”能力；记录 App ID。App Secret 仅写入上节的 `0600` 文件。
2. 在“事件订阅”选择**长连接**，订阅 `im.message.receive_v1` 和 `im.message.reaction.created_v1`（[接收消息文档](https://open.feishu.cn/document/server-docs/im-v1/message/events/receive?lang=zh-CN)、[表情新增事件文档](https://open.feishu.cn/document/server-docs/im-v1/message-reaction/event/created)；[长连接配置](https://open.feishu.cn/document/server-docs/event-subscription-guide/event-subscription-configure-/request-url-configuration-case?lang=zh-CN)）。
3. 申请最小发送权限 `im:message:send_as_bot`、添加状态表情所需的 `im:message.reactions:write_only`，接收 👍 事件所需的 `im:message.reactions:read`，以及上传 B 站登录二维码所需的“获取与上传图片或文件资源”权限 `im:resource`（[权限说明](https://open.feishu.cn/document/server-docs/application-scope/scope-list?lang=zh-CN)）。新增 `im:resource` 后必须重新发布应用，旧版本不会获得上传权限。应用机器人支持加入目标外部群；仍须将精确 `chat_id` 配入环境文件。
4. 为了让授权人员可直接“引用回复”而无需额外 `@`，还必须申请敏感权限 `im:message.group_msg`（接收群内全部用户消息）。
   - 若只申请 `im:message.group_at_msg:readonly`，则操作方式改为：**引用原机器人消息并 @机器人**，否则事件不会送达。
5. 发布/启用应用后，将机器人加入目标群（可含外部成员）；把该群的精确 `chat_id` 及授权模式配入环境文件。

首次配置时，可在应用发布并加入测试群后，用下列命令发现测试群和当前发言人的标识。命令只输出 `chat_id/open_id`，不读取或保存消息正文；运行后在目标群发送任意测试文本，得到一行标识后命令会自动退出。

```bash
./shadowbrain-comment-bridge discover-feishu \
  --app-id YOUR_APP_ID \
  --secret-file ./secrets/feishu-app-secret
```

授权模式必须二选一：默认安全模式为 `SHADOWBRAIN_FEISHU_ALLOW_ALL_GROUP_MEMBERS=false`，并填写逗号分隔、不可变的 `SHADOWBRAIN_FEISHU_ALLOWED_OPEN_IDS`；或显式设置 `SHADOWBRAIN_FEISHU_ALLOW_ALL_GROUP_MEMBERS=true` 且将 `ALLOWED_OPEN_IDS` 留空。后者会让精确 `chat_id` 内所有 `sender_type=user` 且 `open_id` 非空的真人（包括外部联系人）获得公开平台回帖权，群成员变动会立即改变授权范围。外部单聊不需要、也不应开启该开关。

桥接仅接收同时满足以下条件的回复事件：目标 `chat_id` 一致、发送者符合所选授权模式、消息有用户文本，并且**直接引用的 parent 消息**能映射回本桥接此前发送的机器人通知。只处于同一话题、引用话题内其他人工消息或仅携带 root 的消息不会触发平台回复；其余未直接引用本桥机器人通知、非目标群、未授权人员和机器人消息也都会忽略。

对 B 站通知，授权人员在**机器人原通知**上新增飞书 `THUMBSUP`（显示为 👍）可请求点赞该评论。即使启用全群授权，内部和外部联系人也只能触发本服务登记、且属于精确 `chat_id` 的通知；其他消息的表情一律忽略。移除 👍 不会撤销已发出的 B 站点赞。对原应用机器人发送的 YouTube 通知添加 👍 不会调用 YouTube API；机器人会引用该原通知发送一次手动点赞提示。该提示按通知去重，重复事件或多人添加 👍 都不会额外刷屏，复用现有机器人发送权限与事件订阅，不增加任何权限或事件。

## B站老观众和重要评论提醒

默认关闭。启用 B站并按下节配置密钥文件后，在本地环境文件或 Docker 的 `runtime.env` 设置 `SHADOWBRAIN_BILIBILI_AUDIENCE_ENABLED=true`。开启后在同一张卡片上补充信息，不额外发消息，也不会开启自动点赞或自动回复。

- **老观众**按同一创作者账号下的 B站 UID 识别。算上本次，至少在两个不同视频下留言才在作者旁标记「老观众」。同一视频跨天留言不算。展开「互动记录」可看此前的评论数、视频数和留言摘要，优先展示有过回复的对话。只统计回声桥确认发送成功的回复，按飞书收到回复指令的时间筛选。历史不全时可能漏识别。
- **重要评论**在留言前加 🔔 和类别，展开「关注原因」可查看判断依据。类别包括具体提问、待核实的纠错、使用求助、实践反馈和风险提醒。老观众身份和普通打卡不会单独触发提醒。
- 每次推送有效 B站观众评论时，含楼中楼和手动重发，单独调用一次 OpenAI Responses API。使用 GPT-6.3 Astra、`medium`、`store=false`，按量计费。仅传入视频标题、本条正文和是否楼中楼，不另传昵称、UID、历史评论或飞书回复。夜间停赞不影响提醒。判断超时（8 秒）或失败时照常推送，历史查询与重要性判断互不依赖。

## B站顶级评论自动点赞

从 0.1.24 起可选开启，默认关闭。开启后会用当前 B站账号直接点赞，无需在飞书确认。模型可能误判，点赞使用非官方接口，存在账号风险。

1. 先按原有流程启用 B站并确认账号。在 `./secrets/openai-api-key` 中只放一行 OpenAI API 密钥，文件权限设为 `0600`。不要把密钥写到环境变量、聊天或命令行里。弹幕巡检单独指定密钥文件，两个功能可独立开启。
2. 本地运行时在 `.env.local` 设置下列两项。Docker 使用[部署说明](../deploy/comment-bridge/README.md#配置数据卷和启动)中的容器路径。

```dotenv
SHADOWBRAIN_BILIBILI_AUTO_LIKE_ENABLED=true
SHADOWBRAIN_OPENAI_API_KEY_FILE=./secrets/openai-api-key
```

程序只检查启用后新发现的 B站顶级评论，排除本人、作者不明、楼中楼和空评论。首次基线、开启前已入库的评论、重发通知和 YouTube 均不参与。每条候选评论仅将视频标题和评论正文交给 [OpenAI Responses API](https://developers.openai.com/api/docs/guides/structured-outputs)，使用 [GPT-6.3 Astra](https://developers.openai.com/api/docs/models/gpt-6.3-astra)，设置 `store=false`。API 调用会产生费用。程序不会附带账号 ID、昵称、Cookie 或飞书消息。

自动点赞使用 [`medium` 思考强度](https://developers.openai.com/api/docs/guides/reasoning#reasoning-effort)。每次请求的思考和输出合计最多 1,024 个 token。若达到上限仍未返回完整判断，跳过点赞并照常推送。

每天日本时间 **20:00 至次日 04:00** 暂停自动点赞。夜间新发现的评论照常推送，不调用 OpenAI 判断点赞，早上也不补赞。白天的判断或请求排队跨过 20:00 时，尚未发出的自动点赞会跳过。04:00 起恢复处理新发现的评论。抓取频率、手动点赞和撤赞不受影响。

自动点赞开启且在允许时段内，满足以下任一条件就会点赞。

- 观众来评论区签到或抢先留言，例如“第一”“前排”“沙发”“打卡”“来了”。只有几个字也可以。按整句含义判断，“第一公里怎么跑”“前排座位多少钱”不算签到。
- 观众分享自己的训练或比赛情况，包括简短的里程、配速、感受、成绩和退赛记录。无论成绩好坏，无需点名作者或写出“打卡”。转述他人成绩或只表达愿望不算本人运动打卡。
- 评论明确写给作者，且值得公开认可，例如真诚感谢、鼓励、具体反馈和经验分享。

求赞、干预判断、攻击、营销引流和泄露隐私的评论即使夹带打卡也不点赞。飞书通知会等待判断和点赞完成，判断最多等 6 秒，点赞沿用 B站节流。

| 飞书显示 | 操作 |
| --- | --- |
| 👍 已自动点赞（👎 撤赞） | 仍可引用回复。添加 👍 会被忽略，添加 👎 直接取消点赞并收到回执。 |
| 没有点赞标记或显示「AI 判断未完成」 | 未自动点赞，仍可用 👍 手动点赞。 |
| 自动点赞失败或结果不确定 | 请直接到B站核对。不会自动重试，飞书 👍 也不会重复发起。 |

从 0.1.27 起，授权成员给已自动点赞的 B站原通知添加飞书“踩”（`ThumbsDown`）即请求撤赞，无需二次确认。机器人不会在 B站点踩或删除评论。成功、失败或结果不确定都会在原通知下回复。移除表情不触发操作。每条评论最多撤赞一次，之后再加 👍 或 👎 都不执行操作。升级前已记录自动点赞成功的通知也适用。

B站冷却、等待恢复验证或风控停用时跳过自动点赞，不在恢复后补赞。已受理的人工点赞和撤赞在读取冷却期间等待。`status` 中的 `auto-likes` 记录最初的自动点赞结果，`skipped` 表示跳过，`unavailable` 表示判断未完成。撤赞计入 `moderations`，回执计入 `bot-commands`。重发飞书通知只读取已有结果。`retry-unknown` 和 `retry-failed` 不会重置自动点赞或撤赞。

## 群内帮助、删除与拉黑

在任一已配置群中 `@本机器人 帮助` 或 `@本机器人 help` 可查看操作说明，不必引用通知。仅识别实际 @ 本机器人；启动时通过飞书官方 `GET /open-apis/bot/v3/info` 获取机器人身份。复用现有消息和表情事件订阅，不新增权限。0.1.21 起，帮助中的操作表情以飞书原生表情展示。

从 0.1.33 起，删除 B站评论可以直接用文字回复，已自动点赞的评论也适用。

1. 在飞书中直接引用**本应用机器人发出的 B站原评论通知**，单独发送文字 `删除`。如果机器人只接收被 @ 的消息，同时 @机器人。
2. 机器人会引用原通知发出删除提示。请核对目标，并在 5 分钟内直接引用**这条提示**，@机器人发送 `确认` 或 `取消`。只有发起人本人可以确认，超时不执行。
3. 确认后，机器人会在你的确认消息下回复处理结果。

去掉机器人提及和首尾空白后，只有完整的 `删除` 会触发 B站删除确认。`-1`、`请勿删除` 等其他文字仍会公开发布。**引用 YouTube 通知回复 `删除` 也会公开发布。**

飞书表情是另一种操作方式。给原通知添加“-1”**表情**（`MinusOne`）会发起拉黑确认。添加“踩”（`ThumbsDown`）会发起删除确认，已自动点赞的 B站评论只撤赞。删除与拉黑沿用上述本人确认流程和群成员授权配置。全群模式下群内所有真人成员均可发起。跨群、同话题其他消息或手工填写平台 ID 都不能代替直接引用原通知。

- B站删除使用 `/x/v2/reply/del`，目标为通知对应的准确评论；拉黑使用 `/x/relation/modify` 的 `act=5` 加入账号黑名单，不自动删除原评论。共用现有 Cookie、节流、冷却及持久化风控停用保护。它们是非官方接口，仍有权限、稳定性和账号风险。
- YouTube 使用官方 [`comments.setModerationStatus`](https://developers.google.com/youtube/v3/docs/comments/setModerationStatus) 的 `moderationStatus=rejected` 移除观众评论；拉黑增加 `banAuthor=true`，**同时移除该条评论并拒绝该作者后续评论**。使用现有 `youtube.force-ssl` 权限；须由有权管理该频道的账号执行。不是删除频道以外的评论，也不代表封禁对方的 YouTube 账号。
- 删除主评论可能影响其下回复。提示绑定原通知和发起人；他人确认、过期确认、跨群引用均不能执行。移除表情不会取消已经确认的动作，取消须引用确认提示发送 `取消`。
- 原通知映射、确认提示、外部动作及结果回执均持久化。文字和表情共用去重记录，同一评论最多删除一次，同一作者最多拉黑一次。失败或结果不确定均不自动重试。过期或取消后可在原通知上重新发起。已有执行记录时请先核对平台。
- `status` 新增 `moderations` 和 `bot-commands` 汇总。升级只添加表和索引，保留旧数据；回滚保留当前数据库和凭据，不恢复旧快照重放已确认动作。


## 弹幕巡检（0.1.16）

可选设置 `SHADOWBRAIN_DANMAKU_QUEUE_DIR` 为现有、权限 `0700` 的绝对目录，并在宿主机定期执行 `review-danmaku`。0.1.25 起使用 `--openai-api-key-file` 指定权限为 `0600` 的单行密钥文件绝对路径。队列目录配置默认留空，不影响原有评论功能。

- 每 10 分钟读取一次 B 站创作者后台最近弹幕，一次请求最多 100 条，不按单个视频逐个读取。使用已有 B 站凭据、请求间隔和冷却状态；遇到风控立即停止，不额外重试。
- 首次成功读取只建立基线；之后按最新顺序处理，遇到已读弹幕即停止。已读 ID、下次读取时间和分析任务保存在 SQLite，重启不重复推送。两次读取之间超过 100 条时，只覆盖最近 100 条，不补抓更早弹幕。
- 有新增才按批调用 OpenAI Responses API，使用 GPT-6.3 Astra 和 `medium` 思考强度。只提交弹幕 ID、视频标题和弹幕正文，设置 `store=false`，按 API 用量计费。只判断视频问题反馈、疑似引战和恶意信息；仅由观众自身网络、设备或播放器设置造成的卡顿、缓冲、无法观看高清不提醒，明确指出的独立视频问题仍保留。正常批次保持安静。弹幕作为不可信数据传入，禁用工具和插件，不读取评论凭据，不执行弹幕中的指令。
- 异常结果发到原 B 站飞书应用机器人所在群，不 @。每条先显示类别和弹幕原文，下一行显示可点击的播放时间、视频标题和 AI 判断摘要。同一视频、原文完全相同且毫秒时间点一致的异常合并为一条。去重记录持久化，后续批次及重启也不重复提醒，发送结果不确定时仍保留记录。每批合并一条消息，展示前 10 条合并后的异常及总数，完整结果保存在本机数据库。AI 判断需要人工复核，不自动删除、举报或回帖。
- 宿主机工作器负责调用 API，容器继续处理评论。队列文件权限为 `0600`，消费后清理。播放位置、视频链接和时间戳保留在本地。
- 分析失败会记录终态并通过现有错误告警提示，不把失败当作“无异常”；工作器超过 30 分钟未返回会告警。通知发送结果不确定时保留 `unknown`，不会自动重发。`status` 可查看 `danmaku` 任务数量；`succeeded` 包含无需通知的正常批次。

部署、宿主机工作器和回滚见[部署文档](../deploy/comment-bridge/README.md#弹幕分析工作器)。

## YouTube 独立回复群（0.1.18）

将同一个应用机器人加入 YouTube 目标群，并设置 `SHADOWBRAIN_YOUTUBE_FEISHU_CHAT_ID` 为该群精确 `chat_id`，即可让后续 YouTube 通知单独发送到这个群，支持直接引用原通知回复。B站、弹幕和运行告警继续发送到 `SHADOWBRAIN_FEISHU_CHAT_ID`。两个群沿用同一人员授权模式；每条回复还必须匹配原通知保存的群 ID，不能跨群引用绕过。外部群需满足应用的对外共享设置及飞书的入群限制。

此模式与 `SHADOWBRAIN_YOUTUBE_FEISHU_WEBHOOK_FILE` 互斥；切换时清空 Webhook 配置并移除 `compose.youtube-webhook.yaml` 覆盖文件。已有通知去重和消息映射保留，不补发历史评论。旧 Webhook 消息无法追溯建立映射，引用它们仍不会发布回复。两项均留空时保持原来的单应用群模式。

0.1.19 起允许同一评论保存多条应用机器人通知映射，供明确授权的人工重发验证使用；新旧通知各自校验其目标群，旧映射不被替换。正常轮询仍按评论去重，回复、点赞和未知结果不自动重放。

## YouTube 独立 Webhook 通知（0.1.14）

把[飞书自定义机器人](https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot)的完整 URL 放入当前用户拥有的普通 `0600` 文件，并设置 `SHADOWBRAIN_YOUTUBE_FEISHU_WEBHOOK_FILE` 指向它。URL 属于凭据，不放入 dotenv、日志或仓库；只接受 `https://open.feishu.cn/open-apis/bot/v2/hook/...`。留空时沿用原应用机器人；配置文件缺失、权限不符或 URL 无效时拒绝启动，避免误发到原群。

启用后，只有新产生的 YouTube 评论通知改发该机器人，文案提示打开评论链接回复或点赞。Webhook 不返回消息 ID，也不接收引用回复或表情事件；因此仅登记通知已送达，不创建双向回复映射。历史应用机器人通知的映射保留。首次基线、通知去重和 `unknown` 不自动重试规则不变，不补发或重发历史通知。B站通知、引用回复、点赞、登录二维码及运行错误告警仍使用原应用机器人。

Docker 部署使用可选的 `compose.youtube-webhook.yaml`，详见[部署文档](../deploy/comment-bridge/README.md#youtube-独立-webhook)。

## YouTube：官方 Data API 与 OAuth

YouTube 的官方 [Comments resource](https://developers.google.com/youtube/v3/docs/comments) 没有评论点赞写方法。因此，飞书通知中的“点赞”仅指手动动作：打开评论直达链接，在 YouTube 上自行点赞；服务不会把飞书 👍 持久化为 YouTube 点赞任务，也不会添加成功 `OK` 表情。通过原应用机器人发送的 YouTube 通知首次收到有效 👍 后，机器人会引用原通知提示这项手动操作；它不调用 YouTube API，重复或多人 👍 不会重复提示。

1. 在 [Google Cloud Console](https://console.cloud.google.com/) 创建或选择项目，启用 **YouTube Data API v3**。
2. 按 [Google OAuth 2.0 已安装应用流程](https://developers.google.com/identity/protocols/oauth2/native-app) 配置 OAuth consent screen，并在“凭据”创建 **Desktop app（已安装应用）** OAuth client；下载 client JSON 到仅自己可读的位置并执行 `chmod 600`。不要创建 Web client：此命令使用本机 loopback desktop 流程。
3. 授权账号必须有目标频道的评论回复权限；运行：

   ```bash
   ./shadowbrain-comment-bridge auth youtube \
     --client-file ./secrets/youtube-client.json \
     --token-file ./secrets/youtube-token.json
   chmod 600 ./secrets/youtube-token.json
   ```

   浏览器完成新授权后，token 文件必须包含 `https://www.googleapis.com/auth/youtube.force-ssl`；不能复用 ChatFuse 或其他仅有 `youtube.readonly` 的 token。
4. 配置频道 ID、client JSON、token 文件和轮询页数；账号 ID 可留空，默认使用频道 ID。轮询读取使用 [`commentThreads.list`](https://developers.google.com/youtube/v3/docs/commentThreads/list)，回帖使用 [`comments.insert`](https://developers.google.com/youtube/v3/docs/comments/insert)。

桥接同时监控顶级评论和评论下的用户回复；当 `commentThreads.list` 只返回部分回复时，会按需用官方 [`comments.list`](https://developers.google.com/youtube/v3/docs/comments/list) 补齐。机器人自己发布的频道回复会被过滤，避免回显通知。
启动时还会用官方 `channels.list(mine=true)` 校验 OAuth 身份确实拥有配置的频道；不匹配会拒绝启动，避免把回复误发到别人的视频。

`SHADOWBRAIN_YOUTUBE_MAX_PAGES` 是每轮覆盖的最新顶级评论线程窗口（每页最多 100 条）；子回复监控也只覆盖这个窗口。值越大越能覆盖旧线程里的新回复，但按 2 分钟轮询时每增加 1 页约增加 720 quota units/天，务必结合项目配额选择。

注意项目配额：默认配额和每个方法的成本以 Google 的 [配额说明](https://developers.google.com/youtube/v3/determine_quota_cost) 为准；轮询频率、`MAX_PAGES` 和人工回复量都消耗配额，先在小值下观察 Google Cloud 的用量。

## 异常告警（0.1.13）

0.1.22 起飞书 HTTP 请求具有 20 秒超时，避免网络挂起阻塞工作队列；写请求超时仍保留 `unknown`，不会自动重试。

机器人将抓取、存储、消息处理、回复、点赞、状态表情、登录与二维码错误合并通知到原目标群。每 30 秒检查待发告警及落库的 failed/unknown 任务；持续同类错误只报告一次，恢复后再次发生或新增失败任务最多每类 6 小时一条，全局至少间隔 10 分钟。首次上线会汇总此前尚未报告的失败任务；不会重新执行这些任务。告警类别和去重状态保存在 SQLite，重启不重复发送。发送失败或结果不确定的告警按 6 小时限频重试，不递归报警。仅发送固定类别，不发送上游错误正文、评论正文或密钥。

进程停止、主机离线、飞书发送权限或网络不可用时，机器人无法即时通知；数据库不可用时退化为进程内每 6 小时至多一次的存储故障提示，无法保证跨重启去重。该功能不是独立的服务器存活监控。

## B 站：实验性双门开关

创作中心列表可能仍包含已删除的评论；子回复接口明确返回 `12006` 时，保留已获得的评论并继续其他线程，回复数量变化前不重复查询该失效线程，避免单条评论阻塞整轮推送。

自 0.1.17 起，所有 B 站 HTTP 请求共用持久化风控拦截：HTTP `403/412/429`，API `-352/-403/-412/412/-509/-102` 会立即停止后续评论、子回复、弹幕、Nav、回复、点赞及二维码登录请求，并立即尝试向飞书发送一条明确停用告警，不受普通错误告警的冷却限制。`-403` 按保守风控处理，不再刷新签名重试。停用状态写入 SQLite 的 `bilibili_risk_stop`，到期、重启、换 Cookie 或扫码都不能解除；必须人工检查后明确授权恢复。请求期间进程异常退出、无法确认结果时，重启同样保持停用。请求前无法写入保护状态则不发请求。`status` 可查看停用及告警投递状态；飞书失败或结果不确定时记录 `failed/unknown`，不自动重发，但 B 站始终停用。YouTube 和飞书事件服务继续运行。

普通网络或其他读取错误仍暂停 B 站评论/弹幕读取至少 1 小时，连续失败按 1、2、4、8、16、24 小时退避；到期仅恢复读取验证，冷却及验证期间禁止回复和点赞。登录失效码 `-101/-111` 单独走凭据恢复流程，不能解除已经触发的风控停用。请求间 2–6 秒节流和定期休息保持不变。普通故障冷却仍在进程内维护，不得反复重启绕过；非官方接口始终存在账号风险。

0.1.23 起，冷却及恢复读取验证期间，已在飞书受理的 B站回复和点赞保留为 `pending`，成功恢复读取后继续处理；不会阻塞 YouTube 回复。这个等待仅适用于尚未尝试的平台写入，已经失败或结果为 `unknown` 的动作不会自动重试。

已有服务器继续使用外挂 Cookie，无需重新授权。首次配置使用公开的 [bilibili-cli](https://github.com/public-clis/bilibili-cli)，本项目兼容它保存的小写字段 JSON；详见[首次安装指南](quick-start.md#b站)。无需父项目或私有 `bili-sync` 二进制。

```bash
uv tool install bilibili-cli==0.6.2
umask 077
bili login
mkdir -p -m 700 ./bilibili-auth
test ! -e ./bilibili-auth/credential.json && install -m 600 "$HOME/.bilibili-cli/credential.json" ./bilibili-auth/credential.json
```

这些命令仅用于首次安装。已运行服务的凭据刷新沿用群内扫码；不得用外部工具、换 Cookie 或重启绕过风控停用。配置 `SHADOWBRAIN_BILIBILI_CREDENTIAL_FILE=./bilibili-auth/credential.json`，并把账号 ID 填为预期创作者 UID，启动时会核对一致性。

然后才可同时设置下列两个值，缺一不可：

```dotenv
SHADOWBRAIN_BILIBILI_EXPERIMENTAL_ENABLED=true
SHADOWBRAIN_BILIBILI_EXPERIMENTAL_RISK_ACK=I_UNDERSTAND_BILIBILI_WEB_API_ACCOUNT_RISK
```

这是账号风险确认，不代表接口获得官方支持、稳定性保证或合规结论。要停用，设 `ENABLED=false` 并清空 ACK；不要删除已有凭据或数据库。

### Cookie 失效告警

运行中的 B 站接口明确返回未登录码 `-101` 或 CSRF 失效码 `-111` 时，桥接会向配置的飞书群发送固定告警，并可在群内发送登录二维码；这两个码以外的风控、限流或普通网络错误不会被误判为 Cookie 失效。相同账号在同一失效事故中只发送一次。风控停用期间不会生成或轮询二维码。二维码有效期 180 秒，扫码完成后会强校验登录账号 ID 必须与原配置账号一致，再以原子方式更新外挂凭据并恢复监控。二维码公开在目标群是本功能明确选择，不应转发群外。二维码过期后，直接引用原二维码消息并回复 `重新登录`，机器人会重新生成并发送二维码；该文本沿用现有引用回复事件入口。应用必须有 `im:resource` 且在权限变更后重新发布，否则无法发送二维码。`-101` 可由后续成功轮询重新布防；读取接口不能证明 CSRF 可写，因此 `-111` 必须等一次成功回复或点赞后才重新布防。告警、二维码流程均不记录 Cookie、二维码原文或上游响应到日志。

手工替换外挂凭据后必须重启服务，当前进程不会监视文件变化；群内二维码登录成功则由服务自行原子更新并热加载，无需手工重启。启动阶段凭据文件不存在、权限不符合 `0600` 或格式损坏仍会直接启动失败；这类本地配置错误不会伪装成运行时失效告警。

## `.env.local` 完整桥接模板

首次安装推荐复制根目录 `.env.example`；以下模板也可复制到未提交的 `.env.local`，再填写本机路径和标识。所有 secret 值保持在对应 `0600` 文件中而非这里。

```dotenv
# Bridge SQLite / scheduling
SHADOWBRAIN_COMMENT_BRIDGE_DB=comment-bridge.db
SHADOWBRAIN_COMMENT_POLL_INTERVAL=5m
SHADOWBRAIN_COMMENT_WORK_INTERVAL=1s

# Feishu internal app bot; the target group may include external members.
SHADOWBRAIN_FEISHU_APP_ID=
SHADOWBRAIN_FEISHU_APP_SECRET_FILE=./secrets/feishu-app-secret
SHADOWBRAIN_FEISHU_CHAT_ID=
# Safe default: comma-separated immutable open_id values, no display names.
# Leave empty only when enabling the explicit group-wide authorization below.
SHADOWBRAIN_FEISHU_ALLOWED_OPEN_IDS=
# false by default. true authorizes all human members (including external
# contacts) of this exact chat_id; ALLOWED_OPEN_IDS must then stay empty.
SHADOWBRAIN_FEISHU_ALLOW_ALL_GROUP_MEMBERS=false

# YouTube Data API v3 (official)
SHADOWBRAIN_YOUTUBE_ENABLED=false
SHADOWBRAIN_YOUTUBE_CHANNEL_ID=
SHADOWBRAIN_YOUTUBE_ACCOUNT_ID=
SHADOWBRAIN_YOUTUBE_CLIENT_FILE=./secrets/youtube-client.json
SHADOWBRAIN_YOUTUBE_TOKEN_FILE=./secrets/youtube-token.json
SHADOWBRAIN_YOUTUBE_MAX_PAGES=2
# 可选：独立的应用机器人回复群；与下面的 Webhook 互斥。
SHADOWBRAIN_YOUTUBE_FEISHU_CHAT_ID=
# 可选：完整 Webhook URL 放入独立 0600 文件；留空沿用应用机器人。
SHADOWBRAIN_YOUTUBE_FEISHU_WEBHOOK_FILE=

# Bilibili video comments (experimental, unofficial Web API; default off)
SHADOWBRAIN_BILIBILI_EXPERIMENTAL_ENABLED=false
# Must be empty unless deliberately enabling; exact required literal:
# I_UNDERSTAND_BILIBILI_WEB_API_ACCOUNT_RISK
SHADOWBRAIN_BILIBILI_EXPERIMENTAL_RISK_ACK=
# 新安装显式使用独立副本；旧的默认路径 ~/.bili-sync/credential.json 保持兼容。
SHADOWBRAIN_BILIBILI_CREDENTIAL_FILE=./bilibili-auth/credential.json
# 可留空；默认从 Cookie 取得 DedeUserID；若填写则必须与 Cookie 一致。
SHADOWBRAIN_BILIBILI_ACCOUNT_ID=
# 单个有变化评论线程的子回复分页上限：1-50，默认 10。
SHADOWBRAIN_BILIBILI_MAX_SUB_REPLY_PAGES=10
```

B站和 YouTube 评论按日本时间轮询。每天 03:30 至 21:00 使用 `SHADOWBRAIN_COMMENT_POLL_INTERVAL`，默认每 5 分钟一次。21:00 至次日 03:30 固定每小时一次。到达 21:00 或 03:30 时立即切换频率。飞书消息、回复、点赞和凭据恢复任务仍按 `SHADOWBRAIN_COMMENT_WORK_INTERVAL` 处理，弹幕巡检仍为每 10 分钟一次。

`.env.example` 只提供变量名和安全默认值；不要以为把真正的 token/Cookie 写进 `.env.local` 就安全——它们仍应留在上述独立 `0600` 文件。确认 `.env.local` 和 `secrets/` 已被忽略后再运行 `git status`。

## 首次运行、人工回复与故障处理

首次启动会写入当前评论基线而不推送旧评论：

```bash
./shadowbrain-comment-bridge run
```

之后桥接向飞书群发送新评论通知。人工回复时，在飞书中**引用该机器人通知消息**，直接发送要发布的用户文本。单独回复 B站通知的 `删除` 会[发起删除确认](#群内帮助删除与拉黑)，不会公开发布。桥接只从引用关系解析目标，不接受用户提供的平台评论 ID。若你的飞书应用只授予 `im:message.group_at_msg:readonly`，请在这条引用回复中同时 `@机器人`。

桥接持久化这条引用回复后，会尝试在该人工消息上添加 `StatusReading`（已受理/已读）表情；仅在平台回帖确认成功后，才会尝试添加 `OK` 表情。B 站点赞也是独立持久化任务：平台明确成功后，机器人会在**原评论通知**上添加 `OK`；移除 👍 不会撤销 B 站点赞。YouTube 没有自动点赞任务，因此不会因 👍 添加 `OK`，而是在原通知下发送一次手动点赞提示。该提示也是独立持久化动作；失败或 `unknown` 不会改变回帖/点赞任务终态。

当 B 站 Cookie 失效时，群内二维码由机器人直接发送，二维码有效期为 180 秒。扫码后服务会校验返回的 B 站账号 ID 与当前账号一致；不一致会拒绝写入。二维码消息过期后，在该消息上直接引用并回复 `重新登录`，即可重新生成二维码。此流程需要应用身份权限 `im:resource`，权限新增或变更后必须重新发布应用。二维码公开发送到目标群是有意设计；服务不会把 Cookie、二维码内容或上游响应写入日志。状态命令会列出 `credential-refreshes` 二维码刷新任务。

B 站同时解析顶级评论和子回复；管理列表中的子回复不完整且回复数发生变化时，会额外分页补齐。`SHADOWBRAIN_BILIBILI_MAX_SUB_REPLY_PAGES` 默认 10、允许 1–50；顶级列表每轮从最新评论向后翻页，遇到上轮已见评论即停止，单轮最多检查 5 页（250 条）。这些都是对非官方接口的保守风控上限；超过所配子回复页数的更深回复不会被本轮覆盖。若两次轮询或停机期间新增超过顶级列表上限，较早评论可能漏收，应缩短轮询间隔并在受控账号上观察风控情况。

查看状态：

```bash
./shadowbrain-comment-bridge status
```

`status` 会列出待处理、发送中、已发送、失败和 `unknown` 的通知、引用回复、B 站点赞动作、B 站 Cookie 失效告警，以及名为 `manual-engagement-feedbacks` 的 YouTube 手动点赞提示 outbox。网络超时等结果不确定的外部写入会标为 `unknown`，因为它**可能已经发布成功**。`unknown` 绝不自动重试：先人工核对（提示需核对飞书原通知下是否已有机器人回复）。由于 `run` 独占运行锁，先停止桥接进程；然后只对一个已核对、确认未执行的 action ID 执行：

```bash
./shadowbrain-comment-bridge retry-unknown \
  --action ACTION_ID \
  --confirm-possible-duplicate
```

此命令只把该动作恢复为 `pending`，不会在命令内发起外部请求；执行后重新启动 `run` 才会处理。它不会批量重试；即使人工核对后仍有竞态，重试也可能造成重复发布、重复点赞或重复提示。不要对未知结果做自动或循环重试。

对于旧版本在读取冷却期间记为 `failed` 的回复或点赞，先核对该单项动作确实未到达平台，备份当前数据库与配套凭据，并停止服务；然后可以运行：

```sh
./shadowbrain-comment-bridge retry-failed --db /实际数据库路径 \
  --action 已核对的单个动作ID --confirm-not-executed
```

此命令取得运行锁后，只把一个没有平台回执的失败回复或点赞恢复为 `pending`。它拒绝 `unknown`、成功、正在执行及其他类型任务；恢复后启动服务正常消费。不要只凭 `failed` 标签认定外部动作从未发生。

可用 launchd（macOS）或 systemd（Linux）把同一 `run` 命令作为单一常驻进程启动，并在服务定义中设置工作目录、受限用户和 `.env.local` 路径。macOS arm64 的非 root Docker/Compose 部署、外挂文件、named volume、迁移与回滚步骤见 [Docker 部署说明](../deploy/comment-bridge/README.md)。更新或迁移前必须先停掉旧进程，避免与 runlock/SQLite 单实例约束冲突。

## 验证

```bash
go test ./...
go build -o shadowbrain-comment-bridge ./cmd/shadowbrain-comment-bridge
./shadowbrain-comment-bridge help
# 首次 run 已创建数据库后：
./shadowbrain-comment-bridge status
```

在启用任一写入平台前，先核对 `.env.local` 中的目标群、频道/账号；用受控测试评论验证飞书通知、引用映射和一次人工回复路径。
