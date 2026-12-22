# OpenCode Instructions

## 避免过度验证

完成任务后（如 git push、commit、build），不要重复检查状态。

### 规则

1. **信任命令输出**：命令返回成功后，不再重复检查相同状态
2. **避免循环**：不要陷入"检查→确认→再检查"的模式
3. **一次验证足够**：不要过度确认已完成的操作
4. **直接总结**：任务完成后直接总结结果，不展示验证过程

### 示例

❌ 错误做法：
```
git push origin main  # 成功
git status            # 检查状态
git log --oneline -3  # 检查日志
git tag -l            # 检查标签
git log --oneline -1  # 再次检查
```

✅ 正确做法：
```
git push origin main  # 成功
# 直接总结：已提交并推送到 GitHub
```

### 适用场景

- Git 操作（commit、push、tag）
- 构建操作（build、compile）
- 文件操作（create、edit、delete）
- 部署操作（deploy、copy）

任务完成后，直接告诉用户结果，不要反复验证。