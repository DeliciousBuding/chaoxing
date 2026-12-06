import * as React from "react";
import { ArrowUpRight, Download, Eye, FileText, Paperclip, X } from "lucide-react";
import { api } from "../lib/api";
import { Card, CardContent, CardHeader, CardTitle } from "../components/ui/card";
import { Button } from "../components/ui/button";
import { Badge } from "../components/ui/badge";
import { EmptyState, ErrorBanner, JsonBlock, Loading, MetaSummary, PageHeader } from "../components/common";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../components/ui/table";
import { labelFor } from "../lib/labels";
import { useUIStore } from "../lib/store";

export function Assignments() {
  const session = useUIStore((state) => state.session);
  const setPage = useUIStore((state) => state.setPage);
  const [actionItems, setActionItems] = React.useState<any>(null);
  const [assignments, setAssignments] = React.useState<any>(null);
  const [summaryDetail, setSummaryDetail] = React.useState<any>(null);
  const [attachmentPreview, setAttachmentPreview] = React.useState<any>(null);
  const [detail, setDetail] = React.useState<any>(null);
  const [drafts, setDrafts] = React.useState<any>(null);
  const [error, setError] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [loaded, setLoaded] = React.useState(false);

  async function load() {
    setBusy(true);
    setError("");
    try {
      const all = await api.call("list_assignments", { status: "all", limit: 100 });
      const allData = all.data ?? {};
      const rows: any[] = allData.items ?? [];
      const pending = rows.filter((row) => row.submission_state !== "submitted");
      setAssignments(allData);
      setActionItems({
        ...allData,
        items: pending.map((row) => ({
          kind: "assignment",
          action: row.submission_state === "pending" ? "review_assignment" : "review_state",
          assignment: row,
          inferred: false
        })),
        total_in_feed: pending.length,
        has_more: false
      });
      setLoaded(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      setLoaded(true);
    } finally {
      setBusy(false);
    }
  }

  React.useEffect(() => {
    void load();
  }, []);

  const actions: any[] = actionItems?.items ?? [];
  const rows: any[] = assignments?.items ?? [];

  async function loadSummaryDetail(row: any) {
    setBusy(true);
    setError("");
    setSummaryDetail(null);
    setAttachmentPreview(null);
    try {
      const result = await api.call("get_assignment", { id: row.id });
      setSummaryDetail(result.data);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function previewAttachment(att: any) {
    if (!att?.object_id) return;
    setBusy(true);
    setError("");
    try {
      const res = await api.call("read_attachment", {
        object_id: att.object_id,
        filename: att.name || ""
      });
      setAttachmentPreview(res.data);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function loadQuestions(row: any) {
    setBusy(true);
    setError("");
    setDetail(null);
    setDrafts(null);
    try {
      const result = await api.call("get_assignment_questions", { id: row.id });
      setDetail(result.data);
      const job = result.data.job ?? {};
      if (job.course_id && job.class_id && result.data.job_id) {
        const draftResult = await api.call("list_work_drafts", {
          course_id: job.course_id,
          class_id: job.class_id,
          job_id: result.data.job_id
        });
        setDrafts(draftResult.data);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function generateDraft() {
    if (!detail?.job_id) return;
    const job = detail.job ?? {};
    if (!job.course_id || !job.class_id) {
      setError("作业题目结果缺少 course_id / class_id");
      return;
    }
    if (!window.confirm("使用配置的题库 / LLM 生成本地草稿？不会提交上游。")) return;
    setBusy(true);
    setError("");
    try {
      const result = await api.call("answer_work", {
        course_id: job.course_id,
        class_id: job.class_id,
        job_id: detail.job_id
      });
      setDrafts(result.data);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  const detailMeta = summaryDetail?.detail_meta ?? {};
  const detailQuestions: any[] = Array.isArray(summaryDetail?.questions) ? summaryDetail.questions : [];
  const detailAttachments: any[] = Array.isArray(summaryDetail?.attachments) ? summaryDetail.attachments : [];

  return (
    <div className="space-y-5">
      <PageHeader
        title="待办与作业"
        meta={
          <Badge variant={!loaded ? "secondary" : error ? "destructive" : actions.length > 0 ? "warning" : "secondary"}>
            {!loaded ? "读取中" : error ? "读取失败" : actions.length > 0 ? "有待处理" : "暂无待办"}
          </Badge>
        }
        actions={
          <>
            {session?.capabilities?.tool_scopes?.includes("chaoxing.work") && (
              <Button size="sm" variant="ghost" onClick={() => setPage("work")}>
                作业答题
                <ArrowUpRight className="h-3.5 w-3.5" />
              </Button>
            )}
            <Button size="sm" variant="outline" onClick={() => void load()} disabled={busy}>
              刷新待办
            </Button>
          </>
        }
      />
      <ErrorBanner error={error} />

      <Card>
        <CardHeader>
          <CardTitle>待处理事项</CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          {actionItems && <MetaSummary data={actionItems} />}
          {busy && !actionItems ? (
            <Loading />
          ) : !loaded ? null : !actionItems ? (
            <EmptyState bare title="待办读取失败" />
          ) : actions.length === 0 ? (
            <EmptyState bare title="当前没有明确待办" />
          ) : (
            <div className="divide-y divide-border rounded-control border border-border">
              {actions.map((item, index) => (
                <div key={index} className="flex items-center justify-between gap-3 px-3 py-2.5">
                  <div className="min-w-0">
                    <div className="flex min-w-0 items-center gap-2">
                      <Badge variant={item.kind === "assignment" ? "warning" : "secondary"} title={item.kind}>
                        {labelFor("actionKind", item.kind)}
                      </Badge>
                      <span className="truncate text-[13px] font-medium">
                        {item.assignment?.title ?? item.exam?.title ?? item.notice?.title ?? "未命名"}
                      </span>
                    </div>
                    <div className="mt-1 truncate text-[11px] text-muted-foreground">
                      {item.assignment?.course ?? item.exam?.course ?? "—"}
                      <span aria-hidden="true"> · </span>
                      {labelFor("action", item.action)}
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    {item.assignment?.remaining && (
                      <div className="text-[11px] text-warning-text">{item.assignment.remaining}</div>
                    )}
                    {item.assignment?.id && (
                      <Button size="sm" variant="ghost" onClick={() => void loadSummaryDetail(item.assignment)} disabled={busy}>
                        查看详情
                      </Button>
                    )}
                  </div>
                </div>
              ))}
            </div>
          )}
        </CardContent>
      </Card>

      {summaryDetail && (
        <Card>
          <CardHeader>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <CardTitle>
                  <FileText className="mr-2 inline h-4 w-4" />
                  作业详情 · {summaryDetail.assignment?.title || "未命名"}
                </CardTitle>
                <div className="mt-1 text-xs text-muted-foreground">
                  {summaryDetail.assignment?.course || "—"}
                  {summaryDetail.start_time ? ` · 开始 ${summaryDetail.start_time}` : ""}
                  {summaryDetail.deadline ? ` · 截止 ${summaryDetail.deadline}` : ""}
                </div>
              </div>
              <Button size="sm" variant="ghost" onClick={() => setSummaryDetail(null)}>
                <X className="h-4 w-4" />
              </Button>
            </div>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="flex flex-wrap gap-2">
              {detailMeta.question_count != null && <Badge variant="secondary">题量 {detailMeta.question_count}</Badge>}
              {detailMeta.full_score && <Badge variant="secondary">满分 {detailMeta.full_score}</Badge>}
              {detailMeta.score && <Badge variant="success">得分 {detailMeta.score}</Badge>}
              {detailAttachments.length > 0 && <Badge variant="secondary">附件 {detailAttachments.length}</Badge>}
            </div>

            {detailMeta.teacher_comment && (
              <div className="rounded-control border border-border bg-muted/25 p-3 text-xs leading-5">
                <span className="font-medium">教师评语：</span>
                {detailMeta.teacher_comment}
              </div>
            )}

            {detailAttachments.length > 0 && (
              <div className="space-y-2">
                <div className="text-xs font-medium text-muted-foreground">
                  <Paperclip className="mr-1.5 inline h-3.5 w-3.5" />
                  作业附件与内嵌文件
                </div>
                <div className="divide-y divide-border rounded-control border border-border">
                  {detailAttachments.map((att, idx) => (
                    <div key={`${att.object_id || att.name}-${idx}`} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
                      <div className="min-w-0">
                        <div className="truncate text-[13px] font-medium">{att.name}</div>
                        <div className="text-[11px] text-muted-foreground">
                          {att.kind === "image" ? "内嵌图片" : "附件文件"}
                          {att.object_id ? ` · ${att.object_id.slice(0, 10)}…` : ""}
                        </div>
                      </div>
                      {att.object_id && (
                        <div className="flex items-center gap-1.5">
                          {att.kind !== "image" && (
                            <Button size="sm" variant="outline" disabled={busy} onClick={() => void previewAttachment(att)}>
                              <Eye className="mr-1 h-3.5 w-3.5" />
                              阅读正文
                            </Button>
                          )}
                          <a
                            href={`/api/attachments/download?object_id=${encodeURIComponent(att.object_id)}&filename=${encodeURIComponent(att.name || "")}`}
                            className="inline-flex h-8 items-center rounded-control border border-border px-2.5 text-xs font-medium hover:bg-muted"
                          >
                            <Download className="mr-1 h-3.5 w-3.5" />
                            下载
                          </a>
                        </div>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            )}

            {attachmentPreview && (
              <div className="space-y-2 rounded-control border border-border bg-muted/20 p-3">
                <div className="flex items-center justify-between gap-2">
                  <div className="text-xs font-medium">
                    文件正文预览 · {attachmentPreview.filename} ({attachmentPreview.format})
                  </div>
                  <Button size="sm" variant="ghost" onClick={() => setAttachmentPreview(null)}>
                    <X className="h-3.5 w-3.5" />
                  </Button>
                </div>
                {attachmentPreview.readable ? (
                  <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-words rounded bg-background p-3 font-sans text-xs leading-5">
                    {attachmentPreview.content || "（文件内容为空）"}
                  </pre>
                ) : (
                  <div className="text-xs text-muted-foreground">
                    该格式（{attachmentPreview.format}）暂不支持纯文本提取，请点击上方「下载」获取原文件。
                  </div>
                )}
              </div>
            )}

            {detailQuestions.length > 0 ? (
              <div className="space-y-3">
                <div className="text-xs font-medium text-muted-foreground">具体题目与作答内容</div>
                {detailQuestions.map((q, idx) => (
                  <article key={idx} className="space-y-2 rounded-control border border-border bg-muted/15 p-3">
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge variant="secondary">第 {q.index} 题</Badge>
                      {q.type && <Badge variant="secondary">{q.type}</Badge>}
                      {q.score && <span className="text-[11px] text-muted-foreground">{q.score}</span>}
                    </div>
                    <div className="whitespace-pre-wrap text-[13px] font-medium leading-5">{q.title}</div>
                    {Array.isArray(q.options) && q.options.length > 0 && (
                      <ul className="space-y-1 pl-3 text-xs text-muted-foreground">
                        {q.options.map((opt: string, oi: number) => (
                          <li key={oi} className="whitespace-pre-wrap">{opt}</li>
                        ))}
                      </ul>
                    )}
                    {q.my_answer && (
                      <div className="rounded bg-background/80 px-2.5 py-1.5 text-xs">
                        <span className="font-medium">我的作答：</span>
                        <span className="whitespace-pre-wrap">{q.my_answer}</span>
                      </div>
                    )}
                    {q.correct_answer && (
                      <div className="rounded bg-background/80 px-2.5 py-1.5 text-xs">
                        <span className="font-medium">参考答案：</span>
                        <span className="whitespace-pre-wrap">{q.correct_answer}</span>
                      </div>
                    )}
                    {q.analysis && (
                      <div className="text-xs text-muted-foreground">
                        <span className="font-medium">解析：</span>
                        {q.analysis}
                      </div>
                    )}
                  </article>
                ))}
              </div>
            ) : (
              <details open className="rounded-control border border-border bg-muted/15 p-3">
                <summary className="cursor-pointer text-xs font-medium text-muted-foreground">页面原文摘要</summary>
                <div className="mt-2 max-h-80 overflow-auto whitespace-pre-wrap break-words text-xs leading-5">
                  {summaryDetail.summary || "—"}
                </div>
              </details>
            )}
          </CardContent>
        </Card>
      )}

      <Card>
        <CardHeader>
          <CardTitle>全部作业</CardTitle>
        </CardHeader>
        <CardContent>
          {assignments && <MetaSummary data={assignments} />}
          {busy && !assignments ? (
            <Loading />
          ) : !loaded ? null : !assignments ? (
            <EmptyState bare title="作业读取失败" />
          ) : rows.length === 0 ? (
            <EmptyState bare title="没有作业数据" />
          ) : (
            <>
              <div className="space-y-3 lg:hidden">
                {rows.map((row, index) => (
                  <article key={row.id ?? index} className="rounded-card border border-border bg-card p-3">
                    <div className="flex items-start justify-between gap-3">
                      <div className="min-w-0">
                        <div className="truncate text-[11px] text-muted-foreground">{row.course}</div>
                        <h2 className="mt-1 text-[14px] font-medium leading-5">{row.title}</h2>
                      </div>
                      <Badge
                        variant={row.submission_state === "pending" ? "warning" : row.submission_state === "submitted" ? "success" : "secondary"}
                        title={row.submission_state}
                      >
                        {labelFor("submission", row.submission_state)}
                      </Badge>
                    </div>
                    <div className="mt-3 flex flex-wrap items-center gap-1.5">
                      <Badge variant={row.availability_state === "open" ? "success" : "secondary"} title={row.availability_state}>
                        {labelFor("availability", row.availability_state)}
                      </Badge>
                    </div>
                    <div className="mt-3 grid grid-cols-2 gap-2">
                      <Button size="sm" variant="secondary" onClick={() => void loadSummaryDetail(row)} disabled={busy}>
                        查看详情
                      </Button>
                      <Button size="sm" variant="outline" onClick={() => void loadQuestions(row)} disabled={busy}>
                        读取答题页
                      </Button>
                    </div>
                  </article>
                ))}
              </div>
              <div className="hidden lg:block">
                <Table label="全部作业">
                  <TableHeader>
                    <TableRow>
                      <TableHead>作业</TableHead>
                      <TableHead>课程</TableHead>
                      <TableHead>提交</TableHead>
                      <TableHead>可用性</TableHead>
                      <TableHead>操作</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {rows.map((row, index) => (
                      <TableRow key={row.id ?? index}>
                        <TableCell className="font-medium">{row.title}</TableCell>
                        <TableCell>{row.course}</TableCell>
                        <TableCell>
                          <Badge
                            variant={row.submission_state === "pending" ? "warning" : row.submission_state === "submitted" ? "success" : "secondary"}
                            title={row.submission_state}
                          >
                            {labelFor("submission", row.submission_state)}
                          </Badge>
                        </TableCell>
                        <TableCell>
                          <Badge variant={row.availability_state === "open" ? "success" : "secondary"} title={row.availability_state}>
                            {labelFor("availability", row.availability_state)}
                          </Badge>
                        </TableCell>
                        <TableCell className="sticky right-0 z-10 border-l border-border bg-card lg:static lg:border-l-0 lg:bg-transparent">
                          <div className="flex items-center gap-1.5">
                            <Button size="sm" variant="secondary" onClick={() => void loadSummaryDetail(row)} disabled={busy}>
                              查看详情
                            </Button>
                            <Button size="sm" variant="outline" onClick={() => void loadQuestions(row)} disabled={busy}>
                              读取答题页
                            </Button>
                          </div>
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </div>
            </>
          )}
        </CardContent>
      </Card>

      {detail && (
        <Card>
          <CardHeader>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <CardTitle>作业题目（可答题模式）</CardTitle>
              </div>
              <Button size="sm" disabled={busy} onClick={() => void generateDraft()}>
                AI 草稿
              </Button>
            </div>
          </CardHeader>
          <CardContent className="space-y-4">
            <MetaSummary data={detail} />
            <div className="space-y-2 lg:hidden">
              {(detail.questions ?? []).map((question: any, index: number) => (
                <article key={question.id ?? index} className="rounded-control border border-border bg-muted/15 p-3">
                  <div className="flex items-start justify-between gap-2">
                    <span className="font-mono text-[11px] text-muted-foreground">{question.id}</span>
                    <Badge title={question.type}>{labelFor("questionType", question.type)}</Badge>
                  </div>
                  <div className="mt-2 whitespace-pre-wrap text-[13px] leading-5">{question.title}</div>
                  <div className="mt-2 whitespace-pre-wrap text-[11px] leading-5 text-muted-foreground">
                    {(question.options ?? []).join(" / ") || "—"}
                  </div>
                </article>
              ))}
            </div>
            <div className="hidden lg:block">
              <Table label="作业题目">
                <TableHeader>
                  <TableRow>
                    <TableHead>题号</TableHead>
                    <TableHead>题目</TableHead>
                    <TableHead>类型</TableHead>
                    <TableHead>选项</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {(detail.questions ?? []).map((question: any, index: number) => (
                    <TableRow key={question.id ?? index}>
                      <TableCell className="font-mono text-xs">{question.id}</TableCell>
                      <TableCell className="max-w-2xl whitespace-pre-wrap">{question.title}</TableCell>
                      <TableCell>
                        <Badge title={question.type}>{labelFor("questionType", question.type)}</Badge>
                      </TableCell>
                      <TableCell className="text-xs text-muted-foreground">
                        {(question.options ?? []).join(" / ") || "—"}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
            {drafts && (
              <div className="space-y-2">
                <div className="text-sm font-medium">本地草稿</div>
                <JsonBlock value={drafts} />
              </div>
            )}
          </CardContent>
        </Card>
      )}
    </div>
  );
}
