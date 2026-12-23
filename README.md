# Cabbage Backend

小白菜工位的本机数据服务。启动后将 [参数表](demo/parameters.csv)、[信号字典](demo/signals.csv)、[切根样例](demo/cut-example.jsonl) 和 [整机样例](demo/machine-example.jsonl) 导入 SQLite，通过 HTTP 查询历史，通过 WebSocket 订阅回放。样例来自固件仓的 `docs/`，编译时嵌入，运行时无需其他仓库或数据库服务。

## 目录结构

```text
main.go                   启动入口与服务生命周期
internal/
  store/                  SQLite、数据模型、JSONL 导入与迁移
  replay/                 固件事件回放、订阅与 NDJSON 输出
  mcd/                    NX UDP 连接、编解码、录制及回放
    testdata/             历史 UDP 配置的兼容性测试数据
  httpapi/                HTTP、WebSocket 接口与集成测试
demo/                     内置样例和信号字典
mcd/                      16 项 MCD 监测配置与联调说明
web/                      浏览器控制台资源
```

## 启动

源码运行需要 Go 1.26 或更新版本，首次获取模块需联网。在后端仓根目录执行

```sh
go run main.go
```

`go run .` 同样适用。启动时优先加载 `mcd/udp.local.json`，文件不存在时加载 `mcd/udp-nx12-control.json`。可用 `-mcd` 指定其他配置；离线回放时使用 `-mcd ""` 关闭 UDP。

也可直接在可写目录中运行编译好的程序。macOS 用 `./bin/cabbage-backend`，Windows x64 用 `.\bin\cabbage-backend.exe`。独立可执行文件支持离线回放；MCD 联调时应随程序提供所需的 UDP 配置及字段表。

默认监听 `127.0.0.1:8080`，在当前工作目录创建 `cabbage.db`。按 Ctrl+C 退出。浏览器打开 [本机控制台](http://127.0.0.1:8080/)。服务没有身份验证，请使用本机环回地址。启动参数可组合使用，例如

```sh
go run . -addr 127.0.0.1:8081 -db trial.db -events demo/cut-example.jsonl
```

`-events` 可额外导入一个 v1 JSONL 文件。上例重复导入后 cut-mock-01 仍应只有 4 条事件。再次启动时给出同一个 `-db` 路径即可读取已导入的实验，回放状态重新从 idle 开始。

## 数据控制台

页头的「目标地址」用于设置当前后端的 MCD UDP 对端，例如 `192.168.42.209:50004`。点击连接会在运行中切换接收目标，保留当前页面和本地 UDP 监听地址。输入 `auto:50004` 可重新学习发送端。目标切换在服务运行期间有效，重启时使用启动配置。MCD 的状态显示与网页 WebSocket 状态分别呈现。

服务将快照和事件按 NDJSON 写入标准输出，每行一个完整的 JSON 对象。启动信息和错误走标准错误。无需打开网页即可通过 POST 触发回放，例如在第一个终端运行 `go run . > stream.jsonl`，在第二个终端执行下方的 curl 命令。

首页顶部为 NX MCD 电机控制区，提供送料电机、刀盘电机启停和实时转速，旁边显示输送带及两只链传动滚轮的反馈。启停需按 [MCD 双向 UDP 配置](mcd/README.md#电机启停nx-双向-udp) 在 NX 映射接收信号。桌面端下方左侧为实时 JSON 日志，右侧按 WebSocket 快照和事件实时显示信号值、来源与相对时间，两栏独立滚动。切根样例显示切根字典，整机样例显示全字典。控制台直接订阅 WebSocket，选择实验后点击「回放」按 1 倍速推送原始消息。可停止、重新播放或通过 GET 查询数据。清屏只清空浏览器日志，页面最多保留最近 600 条输出，并限制累计原始文本长度。长 JSON 点击展开时按需渲染，复制时保留原始文本。普通事件和适度长度的展开内容提供语法高亮。MCD 启用时，右栏可切换至实时仿真反馈，左栏按秒保留原始帧样本。

- `machine-mock-01` 为默认样例。主机运行三个工位的控制逻辑生成 97 条模拟事件，相机本地记录脚本另生成 18 条模拟事件。信号明细显示红外、PWM 占空比、舵机脉宽、推杆和升降方向以及两个气泵输出电平。
- `cut-mock-01` 共 4 条模拟事件。信号明细显示两路红外和刀盘命令的当前值。该样例没有转速数据。

右栏通过 WebSocket 显示实时回放数据和事件的相对毫秒。未收到值时显示 null，方向字段的 −1、0、1 分别表示反向、停止、正向。收到首个值或值变化时右栏高亮约 1 秒。同值重复上报只更新来源和时间。停止后保留当时状态，刷新或重连时用服务端快照恢复。

字典包含切根板 10 项、去黄叶板 7 项、包装板 12 项和 MaixCAM 本地 9 项。相机检测和板端接收独立模拟。固件回放中的电机和舵机字段表示控制命令，实测转速及角度没有采集来源。MCD 接口另外提供仿真反馈。参数表只预置固件使用的 8 条参数。冲洗和干燥在整机正常运行期间常开，现有程序未采集独立反馈，不生成回放事件。`pack.pump.*` 仅表示包装气泵的控制电平。

在 API Ref 搜索框输入路径、请求方法、中文说明或信号名，多个关键字用空格分隔。按 `/` 聚焦，方向键选择，Enter 查看，Esc 清空并退出。选择 GET 直接查询，选择 POST、DELETE 或 WS 仅显示说明。选中信号会在左栏打印定义，并定位右栏中已有的对应行。

## 命令行查询与回放

以下命令使用 POSIX shell。

```sh
base=http://127.0.0.1:8080/api/v1
curl -sS "$base/health"
curl -sS "$base/signals"
curl -sS "$base/parameters?component=cut"
curl -sS "$base/runs"
curl -sS "$base/runs/cut-mock-01/events"
curl -sS "$base/state"
```

若要观察推送，可先在另一终端用 Node.js 22.4+ 订阅。此命令只用于演示，后端本身不依赖 Node.js。

```sh
node -e 'const ws = new WebSocket("ws://127.0.0.1:8080/api/v1/live"); ws.onmessage = e => console.log(e.data)'
```

在定义了 `base` 的终端启动回放。将 speed 设为 2 可缩短到约 2.05 秒。

```sh
curl -sS -X POST "$base/replay" -H 'Content-Type: application/json' -d '{"run":"cut-mock-01","speed":1}'
```

1 倍速下约 4.1 秒完成。中途停止可执行 `curl -sS -X DELETE "$base/replay"`。停止后保留当时的信号值，下一次播放时将字典中的信号全部重置为 null。

| 相对时间 | 模拟信号 | 值 |
| ---: | --- | --- |
| 0 ms | cut.entry_active | true |
| 2000 ms | cut.blade_enable_cmd | true |
| 2600 ms | cut.ir2_active | true |
| 4100 ms | cut.blade_enable_cmd | false |

四条事件的来源均为 `mock`。这些时间是样例的相对时间。开关命令只代表控制请求，不证明机构已实际响应。服务不推算合格品数。

## API v1

遵循固件仓 `docs/api-v1.md`。以下路径均以 `/api/v1` 开头。列表返回 `{"items":[...]}`，空列表为 `{"items":[]}`。

| 方法 | 路径 | 成功响应 |
| --- | --- | --- |
| GET | /health | 可读取三张数据表时返回 `{"status":"ok","storage":"ok"}` |
| GET | /signals | 全部信号定义，含 signal、device、label、unit、kind、availability、description |
| GET | /parameters | CSV 的六列，value 为数值。可加 `?component=cut`，保留不同来源的同名参数 |
| GET | /runs | 每项包含 id、event_count、duration_ms，时长取最大 t_ms |
| GET | /runs/{id}/events | 按 t_ms、source、device、seq 排序，序号只在同一来源同一设备内比较 |
| GET | /state | 初始 run 为空，status 为 idle，signals 全部为 null，signal_meta 为空对象 |
| POST | /replay | 请求包含 run 和正数 speed。成功返回 200 和 playing 快照 |
| DELETE | /replay | 返回停止后的快照。无活动回放时保持原状态，历史记录不变 |
| WS | /live | 先发当前 snapshot，再以 event 推送各事件，状态变化时发 snapshot |

WS 文本消息格式为 `{"type":"snapshot","data":快照}` 或 `{"type":"event","data":事件}`。状态为 idle、playing、completed 或 stopped。快照的 `signals` 包含字典所有键，没有数据时值为 null，零和 false 原样保留。含字典外信号的旧实验可查历史，回放请求返回 400。已收到信号的 `signal_meta[信号名]` 包含其最后一次更新的 source、device、seq、t_ms。字典的 availability 描述信号能力，事件的 source 描述数据来源，mock 始终为模拟数据。每个客户端有 1024 条缓冲，写入超时或队列满会断开，重连后可查询历史补齐。

回放请求只接受一个 JSON 对象，最大 4096 字节。参数无效返回 400，实验不存在返回 404，已有活动回放返回 409，请求过大返回 413，指定了非 JSON 类型返回 415，存储不可用返回 503。业务错误体为 `{"error":"..."}`。

## 导入和扩展

- SQLite 文件启用 WAL，首次启动按 [schema.sql](internal/store/schema.sql) 建表。v1 库自动升级到 user_version=2，保留 parameters、events，新增 signals 表，按 signal 主键同步字典。启动时通过摘要识别旧版内置字典、参考参数和整机样例，匹配时在同一事务内替换为当前数据。其他实验保留。参数按六列去重。事件按 `(run, source, device, seq)` 去重，相同键的内容冲突会回滚该批导入并终止启动。额外文件和内置样例各自成批。
- JSONL 每行一个 v1 对象，行长应小于 64 KiB。必填字段见样例。run、source 及信号去掉工位前缀后的名称使用 1 到 128 个英文字母、数字、下划线、点或连字符，首字符不能是点。device 取 cut、leaf、pack。signal 必须以对应的工位名和点开头。seq 和 t_ms 为非负整数，value 为布尔值或有限数值。
- 当前按批导入、按整次实验读入内存，适用于小规模离线演示。为每次独立实验分配新 run。板端重启标识、时钟同步和多来源状态分区尚未实现。
- [JSONL 导入](internal/store/ingest.go) 支持模拟或已导出的记录。客户端可通过 HTTP 和 WebSocket 读取数据，当前 MCD 实时采集与录制由 [UDP 适配器](mcd/README.md) 提供。

## 验证和构建

测试在临时数据库中验证幂等导入、冲突回滚、重启持久性和排序，用虚拟时钟检查倍速与停止重播，并在本机临时端口运行 HTTP/WS 集成测试。

```sh
go mod verify
go vet ./...
go test ./...
go test -race ./...
CGO_ENABLED=0 go build -trimpath -o bin/cabbage-backend .
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o bin/cabbage-backend.exe .
```

上面两条构建命令适用于 macOS 或 Linux shell。Windows PowerShell 原生构建可用 `go build -trimpath -o bin/cabbage-backend.exe .`。
