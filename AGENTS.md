# WeKBGo-Harness 文档维护

修改插件的用户操作、界面、默认值、安装条件或数据处理方式时，同步更新[图文用户手册](docs/harness/user-guide.md)及相关 README。界面变化时在隔离的 DSH 中重拍受影响的[操作截图](docs/images/harness-user)，只使用脱敏示例资料。

按[插件手册维护](CONTRIBUTING.md#插件手册维护)生成并检查离线 HTML 和 PDF。准备版本时，同步插件清单、手册中的版本和包名、更新日志及[验证记录](docs/harness/README.md)，按[发布指南](docs/harness/release.md)归档并核对校验值。保留历史附件和记录，发布产物不加入 Git。
