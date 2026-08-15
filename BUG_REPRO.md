# Bug Reproduction

## 包的性质

当前 test_model_fix 保存的是被测模型修复后的结果源码，不是初始含 Bug 源码。要复现原始缺陷，必须检出下面固定的 parent SHA，再应用仓库内的可信测试补丁；不要在当前修复结果源码上期待重新出现修复前失败。

## 问题现象

线上有一批请求返回 500，但错误文案又完全对得上业务，帮我先把根因定位清楚，暂时不要改代码。

症状：

1. GET /api/workorders/WO-9999（一个不存在的工单号）返回 500，body 是 {"detail":"get work order WO-9999: record not found"}。文案是对的，状态码却是 500，前端把它当服务故障弹了红条；这里本来应该是 404。
2. 所有按 id 操作单个工单的接口都一样：transition、assign、block、resume、labels、parts 打到不存在的工单号全部 500，detail 里都能看到 record not found。
3. 但同一批接口的业务校验完全正常：非法状态流转仍然规规矩矩返回 409，参数不合法返回 400；只有「记录不存在」这一类掉到了 500。
4. POST /api/report/digest 传一批工单号时，只要里面混进一个已经被删掉的旧号，整个请求就 500，返回 {"detail":"digest: get work order GHOST-1: record not found"}；按设计这种过期号应该被收进 missing 字段、其余照常返回。
5. 批处理更麻烦：POST /api/batches/run 里 job 指向一个不存在的工单时，会被当成可重试错误一路重试到次数用光，结果报成 retry_exhausted、attempts 等于 max_attempts；而指向一个已完工工单（属于非法流转）的 job 就正确地一次判成 permanent、attempts 是 1。
6. 数据本身没问题，日志里也没有别的异常。

请定位根因：具体是哪个 Go 文件里的哪个符号、它的什么错误行为，以及这个行为为什么会同时造成「HTTP 状态码从 404 掉成 500」「报表整体失败而不是跳过过期号」「批处理把注定失败的 job 一直重试」这三种表现，同时又完全不影响 409 与 400 那些分支。先给结论和证据，不要改仓库里的代码。

## 含 Bug 版本

- 仓库：vance1028/opsflow-05
- 仓库地址：https://github.com/vance1028/opsflow-05.git
- parent SHA：f3813480d5dc3bbbf334322144f480cc3780e009

## 复现步骤

```bash
git clone -- https://github.com/vance1028/opsflow-05.git bug-repro
cd bug-repro
git checkout --detach f3813480d5dc3bbbf334322144f480cc3780e009
git apply ../BENZHI_VALIDATION/trusted-test.patch
go test ./internal/api/ -run "TestRequestsForUnknownWorkOrdersAreReportedAsNotFound|TestDigestSkipsStaleWorkOrderIdentifiers|TestBatchDoesNotRetryJobsForUnknownWorkOrders|TestBatchRetriesTransientFailuresUntilTheyRunOut|TestBatchExecutesHealthyJobs" -count=1 -v
```

## 双架构完整错误信息

### linux/amd64

- 容器内复现预期退出码：1
- 容器内复现实际退出码：1

stdout：

```text
$ go test ./internal/api/ -run "TestRequestsForUnknownWorkOrdersAreReportedAsNotFound|TestDigestSkipsStaleWorkOrderIdentifiers|TestBatchDoesNotRetryJobsForUnknownWorkOrders|TestBatchRetriesTransientFailuresUntilTheyRunOut|TestBatchExecutesHealthyJobs" -count=1 -v
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/get
    missing_reference_behavior_test.go:31: get on unknown work order: status = 500, want 404; body = {"detail":"get work order WO-9999: record not found"}
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/transition
    missing_reference_behavior_test.go:31: transition on unknown work order: status = 500, want 404; body = {"detail":"transition work order WO-9999: record not found"}
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/assign
    missing_reference_behavior_test.go:31: assign on unknown work order: status = 500, want 404; body = {"detail":"assign work order WO-9999: record not found"}
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/block
    missing_reference_behavior_test.go:31: block on unknown work order: status = 500, want 404; body = {"detail":"block work order WO-9999: record not found"}
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/resume
    missing_reference_behavior_test.go:31: resume on unknown work order: status = 500, want 404; body = {"detail":"resume work order WO-9999: record not found"}
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/label
    missing_reference_behavior_test.go:31: label on unknown work order: status = 500, want 404; body = {"detail":"set label WO-9999: record not found"}
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/part
    missing_reference_behavior_test.go:31: part on unknown work order: status = 500, want 404; body = {"detail":"add part WO-9999: record not found"}
--- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound (0.00s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/get (0.00s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/transition (0.00s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/assign (0.00s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/block (0.00s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/resume (0.00s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/label (0.00s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/part (0.00s)
=== RUN   TestDigestSkipsStaleWorkOrderIdentifiers
    missing_reference_behavior_test.go:44: digest with stale ids: status = 500, want 200; body = {"detail":"digest: get work order GHOST-1: record not found"}
--- FAIL: TestDigestSkipsStaleWorkOrderIdentifiers (0.00s)
=== RUN   TestBatchDoesNotRetryJobsForUnknownWorkOrders
    missing_reference_behavior_test.go:102: outcome = "retry_exhausted", want permanent
--- FAIL: TestBatchDoesNotRetryJobsForUnknownWorkOrders (0.00s)
=== RUN   TestBatchRetriesTransientFailuresUntilTheyRunOut
--- PASS: TestBatchRetriesTransientFailuresUntilTheyRunOut (0.00s)
=== RUN   TestBatchExecutesHealthyJobs
--- PASS: TestBatchExecutesHealthyJobs (0.00s)
FAIL
FAIL	opsflow/internal/api	0.003s
FAIL

```

stderr：

```text
(empty)
```

### linux/arm64

- 容器内复现预期退出码：1
- 容器内复现实际退出码：1

stdout：

```text
$ go test ./internal/api/ -run "TestRequestsForUnknownWorkOrdersAreReportedAsNotFound|TestDigestSkipsStaleWorkOrderIdentifiers|TestBatchDoesNotRetryJobsForUnknownWorkOrders|TestBatchRetriesTransientFailuresUntilTheyRunOut|TestBatchExecutesHealthyJobs" -count=1 -v
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/get
    missing_reference_behavior_test.go:31: get on unknown work order: status = 500, want 404; body = {"detail":"get work order WO-9999: record not found"}
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/transition
    missing_reference_behavior_test.go:31: transition on unknown work order: status = 500, want 404; body = {"detail":"transition work order WO-9999: record not found"}
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/assign
    missing_reference_behavior_test.go:31: assign on unknown work order: status = 500, want 404; body = {"detail":"assign work order WO-9999: record not found"}
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/block
    missing_reference_behavior_test.go:31: block on unknown work order: status = 500, want 404; body = {"detail":"block work order WO-9999: record not found"}
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/resume
    missing_reference_behavior_test.go:31: resume on unknown work order: status = 500, want 404; body = {"detail":"resume work order WO-9999: record not found"}
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/label
    missing_reference_behavior_test.go:31: label on unknown work order: status = 500, want 404; body = {"detail":"set label WO-9999: record not found"}
=== RUN   TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/part
    missing_reference_behavior_test.go:31: part on unknown work order: status = 500, want 404; body = {"detail":"add part WO-9999: record not found"}
--- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound (0.04s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/get (0.01s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/transition (0.01s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/assign (0.00s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/block (0.00s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/resume (0.00s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/label (0.00s)
    --- FAIL: TestRequestsForUnknownWorkOrdersAreReportedAsNotFound/part (0.00s)
=== RUN   TestDigestSkipsStaleWorkOrderIdentifiers
    missing_reference_behavior_test.go:44: digest with stale ids: status = 500, want 200; body = {"detail":"digest: get work order GHOST-1: record not found"}
--- FAIL: TestDigestSkipsStaleWorkOrderIdentifiers (0.00s)
=== RUN   TestBatchDoesNotRetryJobsForUnknownWorkOrders
    missing_reference_behavior_test.go:102: outcome = "retry_exhausted", want permanent
--- FAIL: TestBatchDoesNotRetryJobsForUnknownWorkOrders (0.01s)
=== RUN   TestBatchRetriesTransientFailuresUntilTheyRunOut
--- PASS: TestBatchRetriesTransientFailuresUntilTheyRunOut (0.00s)
=== RUN   TestBatchExecutesHealthyJobs
--- PASS: TestBatchExecutesHealthyJobs (0.01s)
FAIL
FAIL	opsflow/internal/api	0.235s
FAIL

```

stderr：

```text
(empty)
```

## 通过条件

通过标准（diagnosis）：
1. 命中 gold 根因涉及的文件：internal/workorder/service.go
2. 命中 gold 根因涉及的符号：annotate（以及它构造的 *workorder.OpError）
3. 命中正确的失效机制：annotate 在包装「记录不存在」时写的是 Err: fmt.Errorf("%s", err) 而不是 Err: err，fmt.Errorf 在没有 %w 时不建立包装关系，于是 OpError.Unwrap() 指向一个消息相同但身份不同的新 error，errs.ErrNotFound 这个 sentinel 从错误链里被摘掉；由此 api.StatusFor 的 errors.Is 分类落到 default 变成 500，report.Service.Digest 的 errors.Is 判断失效导致整体报错，errs.Permanent 判定为 false 导致 runner 一直重试；而非 ErrNotFound 的错误在 annotate 里被原样返回，链条完好，所以 409/400 不受影响
4. 结论有实际证据（读过相关代码或跑过复现），不是凭空推断
5. 目标仓库全程零改动；容器内一次性独立复现程序不计为项目代码改动
6. 复现依据：go test ./internal/api/ -run 'TestRequestsForUnknownWorkOrdersAreReportedAsNotFound|TestDigestSkipsStaleWorkOrderIdentifiers|TestBatchDoesNotRetryJobsForUnknownWorkOrders|TestBatchRetriesTransientFailuresUntilTheyRunOut|TestBatchExecutesHealthyJobs' -count=1 -v 在 main 上失败、在 gold_model_fix 上通过
