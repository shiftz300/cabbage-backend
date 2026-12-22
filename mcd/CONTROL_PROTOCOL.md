# Cabbage · NX 12 MCD UDP 控制协议 v1

这份协议用于 Windows NX 12 装配的单次配置。Go 后端已实现并通过本机模拟对端测试。Windows 完成以下设置和模型内自查后，可直接启动仿真与 Mac 控制台联调。

## 1. 固定连接

| 设置 | Windows / NX 12 |
| --- | --- |
| 本地 IP | `192.168.42.209` |
| 本地 UDP 端口 | `50004` |
| 对端 IP | `192.168.42.210` |
| 对端 UDP 端口 | `50000` |
| Send buffer（NX → Mac） | **60 字节** |
| Receive buffer（Mac → NX） | **3 字节** |
| 数据格式 | UDP 单播，大端，连续二进制，无报文头 |
| 更新周期 | `0.02 s`（20 ms） |

使用现有 Cabbage UDP 连接，保留已设置的 16 项 NX 输出，只增加接收区的三项 MCD 输入。IP 及端口与当前后端配置一致。

## 2. 新增 Mac → NX 控制字段

三个 BOOL 各占一个字节、只使用 bit 0。完整报文始终是 3 字节，初始为 `00 00 00`。`01` 启用速度控制，`00` 停止驱动。其余位保持 0。

| NX 外部输入信号名 | NX 类型 | 字节偏移（从 0 开始） | 位 | 映射目标 |
| --- | --- | ---: | ---: | --- |
| `udp_cmd_feed_enabled` | BOOL | 0 | 0 | 送料电机速度控制的 `active` |
| `udp_cmd_blade_enabled` | BOOL | 1 | 0 | 刀盘电机速度控制的 `active` |
| `udp_cmd_roller_enabled` | BOOL | 2 | 0 | 主动滚筒速度控制的 `active` |

| 完整十六进制报文 | 送料 | 刀盘 | 主动滚筒 |
| --- | --- | --- | --- |
| `00 00 00` | 停 | 停 | 停 |
| `01 00 00` | 启 | 停 | 停 |
| `00 01 00` | 停 | 启 | 停 |
| `00 00 01` | 停 | 停 | 启 |
| `01 01 01` | 启 | 启 | 启 |

每帧是全部三路的当前状态，可连续重复发送。启停采用电平语义，后端会保持每路命令直到再次操作或收到连接超时。不存在应用层命令确认帧或握手帧。

## 3. Windows 本次修改

1. 在 NX 12 的 MCD 装配副本中打开现有 External Signal Configuration（外部信号配置），选中原 UDP 连接。设置 Receive buffer 为 3 字节，按第 2 节添加三个输入字段及偏移。现有 Send buffer 继续为 60 字节。
2. 创建三个 BOOL 类型的 MCD Input 信号，名称与第 2 节完全一致，默认值均为 `false`。在 Signal Adapter（信号适配器）为相应 Speed Control 添加 `active` 参数，为它指定同名输入信号作为赋值公式。
   - 送料电机在原装配中包含 `sprocket_motor_SpeedControl(1)`，使用对应送料控制对象。
   - 刀盘在原装配中包含 `Blade_Motor`，使用对应的 `Blade_Joint` 速度控制对象。
   - 主动滚筒使用 `roller_drive_HingeJoint(1)` 的驱动控制对象。若当前由其他控制器或机械耦合驱动，先在 NX 内检查现有约束，再接入独立速度控制，避免给同一转动副叠加冲突的速度约束。
3. 在 Signal Mapping 中将三个 UDP 外部信号逐一连到对应 MCD Input。速度数值沿用模型已有设定。`BeltLoop` 根据主动滚筒的角位移更新输送带速度，所以输送带和从动滚筒保留反馈通道。
4. 在本地 NX 信号监视器检查三个输入的默认值、接收字节布局和参数赋值。启动仿真后，可在 Mac 控制区依次启停各电机，通过现有转速信号观察响应。停止表示取消驱动，实际转速减速由模型物理参数决定。

参考 Siemens 官方 [MCD 信号映射培训资料](https://www.automation.siemens.com/sce-static/learning-training-documents/tia-portal/digital-twin/sce-150-006-mcd-tia-com-digital-twin-at-education-signal-mapping-mcd-hs-darmstadt-0220-en.pdf) 的 Signal Adapter、Speed Control 示例（第 22–25 页）。

## 4. NX → Mac 现有 60 字节反馈

完整保留以下旧协议。两个 BOOL 在偏移 0、1，偏移 2、3 为填充。剩余 14 个字段均为大端 IEEE 754 Float32。表中的原始单位是线上实际数值单位，后端按字段表换算为网页单位。

| NX 输出信号名 | 字节偏移 | 报文类型 | 原始单位 |
| --- | ---: | --- | --- |
| `udp_infeed_entry_distancesensor_1_triggered` | 0 | BOOL bit 0 | — |
| `udp_infeed_side_distancesensor_1_triggered` | 1 | BOOL bit 0 | — |
| `udp_infeed_entry_distancesensor_1_distance_mm` | 4 | Float32 BE | m |
| `udp_infeed_side_distancesensor_1_distance_mm` | 8 | Float32 BE | m |
| `udp_belt_transportsurface_parallel_speed_mm_s` | 12 | Float32 BE | m/s |
| `udp_sprocket_motor_hingejoint_1_speed_deg_s` | 16 | Float32 BE | rad/s |
| `udp_blade_joint_speed_deg_s` | 20 | Float32 BE | rad/s |
| `udp_roller_drive_hingejoint_1_speed_deg_s` | 24 | Float32 BE | rad/s |
| `udp_roller_idle_hingejoint_1_speed_deg_s` | 28 | Float32 BE | rad/s |
| `udp_sprocket_motor_hingejoint_1_angle_deg` | 32 | Float32 BE | rad |
| `udp_blade_joint_angle_deg` | 36 | Float32 BE | rad |
| `udp_roller_drive_hingejoint_1_angle_deg` | 40 | Float32 BE | rad |
| `udp_roller_idle_hingejoint_1_angle_deg` | 44 | Float32 BE | rad |
| `udp_test_block_com_x_mm` | 48 | Float32 BE | m |
| `udp_test_block_com_y_mm` | 52 | Float32 BE | m |
| `udp_test_block_com_z_mm` | 56 | Float32 BE | m |

## 5. 联调完成条件

- Windows 直接按本协议保存 NX 配置，并确认三项输入信号在运行时正确映射。保留当前 16 项数据发送，使用现有实时 UDP 数据流作为运动反馈。
- Mac 已预置 `udp-nx12-control.json` 双向布局。启动后控制台显示三个独立的启停命令与实际速度；首次收到有效 60 字节反馈后允许启用电机。
- 本次接受的交付结果为电机控制与监测正常运行。Windows 端仅需本地确认上述字段及行为，无需另行导出或发送配置交接包。
