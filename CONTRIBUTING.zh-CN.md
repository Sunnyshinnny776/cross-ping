# 参与贡献

[English](./CONTRIBUTING.md) | 简体中文

感谢你参与 cross-ping。提交改动前，请先确认：

1. 改动聚焦于一个明确的问题，不夹带无关的格式调整。
2. 不要提交令牌、应用密钥、真实的消息或会话、工作区或租户 ID、个人路径及其他私人数据，测试和截图中也不要出现。
3. 补充一个没有这次改动就会失败的测试，并运行下面的检查。
4. 用户可见的行为有变化时，同时更新中英文 README 和更新日志。如果改变了保存或发送哪些数据、谁可以发送，
   还要更新 [SECURITY.zh-CN.md](./SECURITY.zh-CN.md)。

较大的功能请先开 Issue 商定范围。安全问题请[私密报告](./SECURITY.zh-CN.md#报告安全漏洞)，不要发到公开 Issue。

## 构建与测试

需要 Go 1.27 或更高版本，不用安装其他工具。

```sh
go build ./cmd/cross-ping
gofmt -l .                                   # 没有输出即为通过
go vet ./... && go vet -tags crossping_test ./...
go test -race ./...
go test -race -tags crossping_test ./...
```

还请确认其他系统仍能构建，例如 `GOOS=windows GOARCH=amd64 go build ./...`。
在 Windows 上运行完整测试时，临时目录和仓库需要位于同一个 NTFS 卷。

测试使用临时目录，并用本地替身代替 Agent、Slack 和飞书。测试不得读取或修改真实的 Agent 配置，
也不得连接真实服务。新测试请使用 `internal/testenv` 进行隔离。

## 什么适合放进 cross-ping

cross-ping 让 Agent 会话互相发现、送达消息和文件、确认结果，同时让人们照常使用自己的 Agent。
判断一个想法是否合适，可以问两个问题：

- 它是否通过 Agent 公开提供的扩展方式实现，而不替换 Agent 的界面？
- 它是否如实？Agent 读到消息后，消息就无法收回。因此，即使应用拥有相应权限，cross-ping 也不提供
  撤回或编辑已发送消息之类的平台功能。

新增依赖需要有充分的理由。

## 分支与发布

开发在 `publish` 分支进行，Pull Request 请提交到 `publish`。完成的内容通过 Pull Request 合入 `main`，
并在 `main` 上打标签发布正式版。预览版使用 `0.2.0-rc.1` 这样的版本号，并标记为 prerelease。

## 许可证

提交贡献即表示你同意以 [Apache License 2.0](./LICENSE) 授权你的贡献。
