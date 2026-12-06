import * as React from "react";
import { ArrowUpRight, CalendarDays, ChevronRight, Download, Eye, FileText, Folder, LibraryBig, Search, X } from "lucide-react";
import { api } from "../lib/api";
import { Card, CardContent, CardHeader, CardTitle } from "../components/ui/card";
import { Button } from "../components/ui/button";
import { Badge } from "../components/ui/badge";
import { Input } from "../components/ui/input";
import { Label } from "../components/ui/label";
import { Select } from "../components/ui/select";
import { EmptyState, ErrorBanner, JsonBlock, Loading, MetaSummary, PageHeader, statusVariant } from "../components/common";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../components/ui/table";
import { labelFor } from "../lib/labels";
import { teachingWeek } from "../lib/teaching-week";
import { useUIStore } from "../lib/store";

const lessonDays = ["周一", "周二", "周三", "周四", "周五", "周六", "周日"];

function lessonRows(raw: any): { rows: any[]; recognized: boolean } {
  const candidates = [raw?.data?.data?.lessonArray, raw?.data?.lessonArray, raw?.lessonArray];
  for (const candidate of candidates) {
    if (Array.isArray(candidate)) return { rows: candidate, recognized: true };
  }
  return { rows: [], recognized: false };
}

function lessonPeriod(row: any) {
  const start = Number(row?.beginNumber);
  const length = Number(row?.length);
  if (!Number.isFinite(start) || start <= 0) return "—";
  if (!Number.isFinite(length) || length <= 1) return `第 ${start} 节`;
  return `第 ${start}–${start + length - 1} 节`;
}

function lessonDay(row: any) {
  const day = Number(row?.dayOfWeek);
  return Number.isFinite(day) && day >= 1 && day <= 7 ? lessonDays[day - 1] : "—";
}

function sortedLessons(rows: any[]) {
  return [...rows].sort((a, b) => {
    const dayDiff = (Number(a?.dayOfWeek) || 0) - (Number(b?.dayOfWeek) || 0);
    if (dayDiff !== 0) return dayDiff;
    return (Number(a?.beginNumber) || 0) - (Number(b?.beginNumber) || 0);
  });
}

type FolderCrumb = { name: string; dataId: string; enc: string };

export function StudyResources() {
  const setPage = useUIStore((state) => state.setPage);
  const [courses, setCourses] = React.useState<any[]>([]);
  const [courseKey, setCourseKey] = React.useState("");
  const [week, setWeek] = React.useState("1");
  const [chapters, setChapters] = React.useState<any>(null);
  const [materials, setMaterials] = React.useState<any>(null);
  const [folderStack, setFolderStack] = React.useState<FolderCrumb[]>([]);
  const [searchKeyword, setSearchKeyword] = React.useState("");
  const [searchMode, setSearchMode] = React.useState(false);
  const [materialPreview, setMaterialPreview] = React.useState<any>(null);
  const [schedule, setSchedule] = React.useState<any>(null);
  const [loadedWeek, setLoadedWeek] = React.useState<number | null>(null);
  const [error, setError] = React.useState("");
  const [busy, setBusy] = React.useState(false);

  const courseKeyFor = (course: any) => `${encodeURIComponent(course.course_id)}:${encodeURIComponent(course.class_id)}`;
  const selectedCourse = courses.find((course) => courseKeyFor(course) === courseKey);

  React.useEffect(() => {
    let active = true;
    Promise.all([api.call("list_courses"), api.watchSchedules().catch(() => null)])
      .then(([courseResult, scheduleResult]) => {
        if (!active) return;
        setCourses(courseResult.data.result ?? []);
        const weekNumber = teachingWeek(new Date(), scheduleResult?.term_start);
        if (weekNumber >= 1 && weekNumber <= 30) setWeek(String(weekNumber));
      })
      .catch((err) => {
        if (active) setError(err instanceof Error ? err.message : String(err));
      });
    return () => {
      active = false;
    };
  }, []);

  async function loadMaterialsFolder(course: any, stack: FolderCrumb[]) {
    setBusy(true);
    setError("");
    setSearchMode(false);
    setMaterialPreview(null);
    try {
      const top = stack[stack.length - 1];
      const args: Record<string, any> = {
        course_id: course.course_id,
        class_id: course.class_id,
        cpi: course.cpi
      };
      if (top?.dataId) {
        args.folder_data_id = top.dataId;
        if (top.enc) args.folder_enc = top.enc;
      }
      const res = await api.call("list_materials", args);
      setMaterials(res.data);
      setFolderStack(stack);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function searchCourseMaterials() {
    if (!selectedCourse || !searchKeyword.trim()) return;
    setBusy(true);
    setError("");
    setMaterialPreview(null);
    try {
      const res = await api.call("find_materials", {
        course_id: selectedCourse.course_id,
        class_id: selectedCourse.class_id,
        cpi: selectedCourse.cpi,
        keyword: searchKeyword.trim(),
        max_depth: 2
      });
      setMaterials(res.data);
      setSearchMode(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function previewMaterial(row: any) {
    if (!selectedCourse || !row?.id) return;
    setBusy(true);
    setError("");
    try {
      const res = await api.call("read_material", {
        course_id: selectedCourse.course_id,
        class_id: selectedCourse.class_id,
        cpi: selectedCourse.cpi,
        data_id: String(row.id)
      });
      setMaterialPreview(res.data);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function load() {
    const weekNumber = Number(week);
    if (!Number.isInteger(weekNumber) || weekNumber < 1 || weekNumber > 30) {
      setError("教学周必须是 1..30 的整数");
      return;
    }
    if (!selectedCourse) {
      setError("请选择课程");
      return;
    }
    setBusy(true);
    setError("");
    setChapters(null);
    setMaterials(null);
    setFolderStack([]);
    setSearchMode(false);
    setMaterialPreview(null);
    setSchedule(null);
    setLoadedWeek(weekNumber);
    const failures: string[] = [];
    try {
      try {
        const chapterResult = await api.call("list_chapters", {
          course_id: selectedCourse.course_id,
          class_id: selectedCourse.class_id,
          cpi: selectedCourse.cpi,
          limit: 100
        });
        setChapters(chapterResult.data);
      } catch (err) {
        failures.push(`章节：${err instanceof Error ? err.message : String(err)}`);
      }
      try {
        const materialResult = await api.call("list_materials", {
          course_id: selectedCourse.course_id,
          class_id: selectedCourse.class_id,
          cpi: selectedCourse.cpi
        });
        setMaterials(materialResult.data);
      } catch (err) {
        failures.push(`资料：${err instanceof Error ? err.message : String(err)}`);
      }
      try {
        const scheduleResult = await api.call("get_schedule", { week: weekNumber });
        setSchedule(scheduleResult.data);
      } catch (err) {
        failures.push(`课表：${err instanceof Error ? err.message : String(err)}`);
      }
      if (failures.length > 0) setError(failures.join("；"));
    } finally {
      setBusy(false);
    }
  }

  const chapterRows: any[] = chapters?.items ?? [];
  const materialRows: any[] = Array.isArray(materials?.items) ? materials.items : [];
  const scheduleInfo = lessonRows(schedule);
  const lessons = sortedLessons(scheduleInfo.rows);

  const downloadHrefFor = (row: any) =>
    `/api/materials/download?course_id=${encodeURIComponent(selectedCourse?.course_id || "")}&class_id=${encodeURIComponent(selectedCourse?.class_id || "")}&cpi=${encodeURIComponent(selectedCourse?.cpi || "")}&data_id=${encodeURIComponent(String(row.id || ""))}&filename=${encodeURIComponent(row.name || "")}`;

  return (
    <div className="space-y-5">
      <PageHeader
        title="课表与资料"
        actions={
          <div className="flex items-center gap-2">
            <a
              href="/api/schedule/ics"
              className="inline-flex h-8 items-center rounded-control border border-border px-2.5 text-xs font-medium hover:bg-muted"
            >
              <Download className="mr-1.5 h-3.5 w-3.5" />
              导出 .ics 日历
            </a>
            <Button size="sm" variant="ghost" onClick={() => setPage("notices")}>
              通知
              <ArrowUpRight className="h-3.5 w-3.5" />
            </Button>
          </div>
        }
      />
      <ErrorBanner error={error} />
      <Card>
        <CardContent className="pt-5">
          <div className="grid gap-3 md:grid-cols-[1fr_140px_auto] md:items-end">
            <div className="space-y-1.5">
              <Label htmlFor="study-course">课程</Label>
              <Select id="study-course" value={courseKey} onChange={(e) => setCourseKey(e.target.value)}>
                <option value="">选择课程…</option>
                {courses.map((course) => (
                  <option key={courseKeyFor(course)} value={courseKeyFor(course)}>
                    {course.name}
                    {course.class ? `（${course.class}）` : ""}
                    {course.retired ? " [已结课]" : ""}
                  </option>
                ))}
              </Select>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="study-week">教学周 (1..30)</Label>
              <Input id="study-week" type="number" min={1} max={30} value={week} onChange={(e) => setWeek(e.target.value)} />
            </div>
            <Button onClick={() => void load()} disabled={busy || !selectedCourse}>
              <CalendarDays className="mr-1.5 h-4 w-4" />
              读取章节 / 资料 / 课表
            </Button>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>章节任务{selectedCourse ? ` · ${selectedCourse.name}` : ""}</CardTitle>
        </CardHeader>
        <CardContent className="space-y-3">
          {chapters && <MetaSummary data={chapters} />}
          {busy && !chapters ? (
            <Loading />
          ) : !chapters ? (
            <EmptyState bare title="选择课程后读取章节任务" />
          ) : chapterRows.length === 0 ? (
            <EmptyState bare title="未发现章节条目" />
          ) : (
            <>
              <div className="space-y-2 md:hidden">
                {chapterRows.map((row, index) => (
                  <article key={`${row.number}-${index}`} className="rounded-control border border-border bg-card p-3">
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <div className="font-mono text-[11px] text-muted-foreground">{row.number}</div>
                        <div className="mt-1 text-[13px] font-medium">{row.title}</div>
                      </div>
                      <Badge variant={statusVariant(row.state)} title={row.state} className="shrink-0">
                        {labelFor("chapterState", row.state)}
                      </Badge>
                    </div>
                    {row.pending_tasks != null && (
                      <div className="mt-2 text-[11px] text-muted-foreground">待做任务点 {row.pending_tasks}</div>
                    )}
                  </article>
                ))}
              </div>
              <div className="hidden md:block">
                <Table label="章节任务">
                  <TableHeader>
                    <TableRow>
                      <TableHead>章节</TableHead>
                      <TableHead>标题</TableHead>
                      <TableHead>状态</TableHead>
                      <TableHead>待做任务点</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {chapterRows.map((row, index) => (
                      <TableRow key={`${row.number}-${index}`}>
                        <TableCell className="font-mono text-xs">{row.number}</TableCell>
                        <TableCell className="font-medium">{row.title}</TableCell>
                        <TableCell>
                          <Badge variant={statusVariant(row.state)} title={row.state}>
                            {labelFor("chapterState", row.state)}
                          </Badge>
                        </TableCell>
                        <TableCell>{row.pending_tasks ?? "—"}</TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </div>
            </>
          )}
        </CardContent>
      </Card>

      <div className="grid gap-4 xl:grid-cols-2">
        <Card>
          <CardHeader className="space-y-3">
            <CardTitle>
              <LibraryBig className="mr-2 inline h-4 w-4" />
              课程资料{selectedCourse ? ` · ${selectedCourse.name}` : ""}
            </CardTitle>
            {selectedCourse && materials && (
              <div className="space-y-2">
                <form
                  className="flex items-center gap-2"
                  onSubmit={(e) => {
                    e.preventDefault();
                    void searchCourseMaterials();
                  }}
                >
                  <div className="relative flex-1">
                    <Search className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-muted-foreground" />
                    <Input
                      value={searchKeyword}
                      onChange={(e) => setSearchKeyword(e.target.value)}
                      placeholder="递归搜索课件/实验报告文件名…"
                      className="h-8 pl-8 text-xs"
                    />
                  </div>
                  <Button type="submit" size="sm" variant="secondary" disabled={busy || !searchKeyword.trim()}>
                    搜索
                  </Button>
                  {searchMode && (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      disabled={busy}
                      onClick={() => {
                        setSearchKeyword("");
                        void loadMaterialsFolder(selectedCourse, []);
                      }}
                    >
                      返回目录
                    </Button>
                  )}
                </form>
                {!searchMode && (
                  <div className="flex flex-wrap items-center gap-1 text-xs text-muted-foreground">
                    <button
                      type="button"
                      className="hover:text-foreground hover:underline"
                      onClick={() => void loadMaterialsFolder(selectedCourse, [])}
                    >
                      根目录
                    </button>
                    {folderStack.map((crumb, idx) => (
                      <React.Fragment key={`${crumb.dataId}-${idx}`}>
                        <ChevronRight className="h-3.5 w-3.5" />
                        <button
                          type="button"
                          className="hover:text-foreground hover:underline"
                          onClick={() => void loadMaterialsFolder(selectedCourse, folderStack.slice(0, idx + 1))}
                        >
                          {crumb.name}
                        </button>
                      </React.Fragment>
                    ))}
                  </div>
                )}
              </div>
            )}
          </CardHeader>
          <CardContent className="space-y-3">
            {materials && <MetaSummary data={materials} />}
            {materialPreview && (
              <div className="space-y-2 rounded-control border border-border bg-muted/20 p-3">
                <div className="flex items-center justify-between gap-2">
                  <div className="text-xs font-medium">
                    课件正文预览 · {materialPreview.filename} ({materialPreview.format})
                  </div>
                  <Button size="sm" variant="ghost" onClick={() => setMaterialPreview(null)}>
                    <X className="h-3.5 w-3.5" />
                  </Button>
                </div>
                {materialPreview.readable ? (
                  <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-words rounded bg-background p-3 font-sans text-xs leading-5">
                    {materialPreview.content || "（文件内容为空）"}
                  </pre>
                ) : (
                  <div className="text-xs text-muted-foreground">
                    该格式（{materialPreview.format}）暂不支持纯文本提取，请点击该文件右侧「下载」获取原文件。
                  </div>
                )}
              </div>
            )}
            {materials ? (
              materialRows.length === 0 ? (
                <EmptyState bare title={searchMode ? "未搜索到匹配资料" : "未发现资料条目"} />
              ) : (
                <>
                  <div className="space-y-2 md:hidden">
                    {materialRows.map((row, index) => (
                      <article key={row.id || `${row.name}-${index}`} className="rounded-control border border-border bg-card p-3">
                        <div className="flex items-start gap-2.5">
                          {row.is_folder ? (
                            <Folder className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
                          ) : (
                            <FileText className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
                          )}
                          <div className="min-w-0 flex-1">
                            <div className="truncate text-[13px] font-medium">{row.name}</div>
                            <div className="mt-0.5 text-[11px] text-muted-foreground">
                              {row.folder_path ? `${row.folder_path} · ` : ""}
                              {row.is_folder ? (row.folder_kind === "tch-courseware" ? "教师课件" : "文件夹") : (row.type || "文件")}
                              {row.size ? ` · ${row.size}` : ""}
                            </div>
                          </div>
                        </div>
                        <div className="mt-2.5 flex flex-wrap gap-1.5">
                          {row.is_folder && row.id && selectedCourse && (
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={busy}
                              onClick={() =>
                                void loadMaterialsFolder(selectedCourse, [
                                  ...folderStack,
                                  { name: row.name, dataId: String(row.id), enc: row.folder_enc || "" }
                                ])
                              }
                            >
                              打开文件夹
                            </Button>
                          )}
                          {!row.is_folder && row.downloadable && row.id && (
                            <>
                              <Button size="sm" variant="outline" disabled={busy} onClick={() => void previewMaterial(row)}>
                                <Eye className="mr-1 h-3.5 w-3.5" />
                                阅读
                              </Button>
                              <a
                                href={downloadHrefFor(row)}
                                className="inline-flex h-8 items-center rounded-control border border-border px-2.5 text-xs font-medium hover:bg-muted"
                              >
                                <Download className="mr-1 h-3.5 w-3.5" />
                                下载
                              </a>
                            </>
                          )}
                        </div>
                      </article>
                    ))}
                  </div>
                  <div className="hidden md:block">
                    <Table label="课程资料">
                      <TableHeader>
                        <TableRow>
                          <TableHead>名称</TableHead>
                          <TableHead>类型</TableHead>
                          <TableHead>大小</TableHead>
                          <TableHead>操作</TableHead>
                        </TableRow>
                      </TableHeader>
                      <TableBody>
                        {materialRows.map((row, index) => (
                          <TableRow key={row.id || `${row.name}-${index}`}>
                            <TableCell>
                              <div className="flex min-w-0 items-center gap-2">
                                {row.is_folder ? (
                                  <Folder className="h-4 w-4 shrink-0 text-muted-foreground" />
                                ) : (
                                  <FileText className="h-4 w-4 shrink-0 text-muted-foreground" />
                                )}
                                <div className="min-w-0">
                                  <div className="truncate font-medium">{row.name}</div>
                                  {row.folder_path && (
                                    <div className="truncate text-[11px] text-muted-foreground">{row.folder_path}</div>
                                  )}
                                </div>
                              </div>
                            </TableCell>
                            <TableCell>
                              {row.is_folder ? (row.folder_kind === "tch-courseware" ? "教师课件" : "文件夹") : (row.type || "—")}
                            </TableCell>
                            <TableCell>{row.size || "—"}</TableCell>
                            <TableCell>
                              <div className="flex items-center gap-1.5">
                                {row.is_folder && row.id && selectedCourse ? (
                                  <Button
                                    size="sm"
                                    variant="outline"
                                    disabled={busy}
                                    onClick={() =>
                                      void loadMaterialsFolder(selectedCourse, [
                                        ...folderStack,
                                        { name: row.name, dataId: String(row.id), enc: row.folder_enc || "" }
                                      ])
                                    }
                                  >
                                    打开
                                  </Button>
                                ) : !row.is_folder && row.downloadable && row.id ? (
                                  <>
                                    <Button size="sm" variant="outline" disabled={busy} onClick={() => void previewMaterial(row)}>
                                      <Eye className="mr-1 h-3.5 w-3.5" />
                                      阅读
                                    </Button>
                                    <a
                                      href={downloadHrefFor(row)}
                                      className="inline-flex h-8 items-center rounded-control border border-border px-2.5 text-xs font-medium hover:bg-muted"
                                    >
                                      <Download className="mr-1 h-3.5 w-3.5" />
                                      下载
                                    </a>
                                  </>
                                ) : (
                                  <span className="text-xs text-muted-foreground">—</span>
                                )}
                              </div>
                            </TableCell>
                          </TableRow>
                        ))}
                      </TableBody>
                    </Table>
                  </div>
                </>
              )
            ) : (
              <EmptyState bare title="尚未读取资料" />
            )}
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>教学周课表{loadedWeek ? ` · 第 ${loadedWeek} 周` : ""}</CardTitle>
          </CardHeader>
          <CardContent>
            {!schedule ? (
              <EmptyState bare title="尚未读取课表" />
            ) : !scheduleInfo.recognized ? (
              <details className="rounded-control border border-border bg-muted/20">
                <summary className="cursor-pointer px-3 py-2.5 text-xs font-medium text-muted-foreground">上游原始数据</summary>
                <div className="px-3 pb-3">
                  <JsonBlock value={schedule} className="max-h-80" />
                </div>
              </details>
            ) : lessons.length === 0 ? (
              <EmptyState bare title="本周没有课程" />
            ) : (
              <>
                <div className="space-y-2 lg:hidden">
                  {lessons.map((row, index) => (
                    <article key={index} className="rounded-control border border-border bg-muted/15 p-3">
                      <div className="flex items-start justify-between gap-2">
                        <span className="text-[13px] font-medium">{row.name || row.courseName || "未命名课程"}</span>
                        <Badge variant="secondary">{lessonDay(row)}</Badge>
                      </div>
                      <div className="mt-1 text-[11px] text-muted-foreground">
                        {lessonPeriod(row)}
                        <span aria-hidden="true"> · </span>
                        {row.location || "教室未标注"}
                        {row.teacherName ? ` · ${row.teacherName}` : ""}
                      </div>
                    </article>
                  ))}
                </div>
                <div className="hidden lg:block">
                  <Table label="教学周课表">
                    <TableHeader>
                      <TableRow>
                        <TableHead className="w-[52px]">星期</TableHead>
                        <TableHead className="w-[78px]">节次</TableHead>
                        <TableHead>课程</TableHead>
                        <TableHead>地点</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {lessons.map((row, index) => (
                        <TableRow key={index}>
                          <TableCell className="whitespace-nowrap">{lessonDay(row)}</TableCell>
                          <TableCell className="whitespace-nowrap font-mono text-xs">{lessonPeriod(row)}</TableCell>
                          <TableCell>
                            <div className="font-medium">{row.name || row.courseName || "未命名课程"}</div>
                            {row.teacherName && <div className="text-[11px] text-muted-foreground">{row.teacherName}</div>}
                          </TableCell>
                          <TableCell className="whitespace-nowrap">{row.location || "—"}</TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>
              </>
            )}
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
