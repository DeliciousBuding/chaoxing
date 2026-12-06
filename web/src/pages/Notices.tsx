import * as React from "react";
import { Search } from "lucide-react";
import { api } from "../lib/api";
import { Card, CardContent, CardHeader, CardTitle } from "../components/ui/card";
import { Button } from "../components/ui/button";
import { Badge } from "../components/ui/badge";
import { Input } from "../components/ui/input";
import { EmptyState, ErrorBanner, Loading, MetaSummary, PageHeader } from "../components/common";
import { formatBeijing } from "../lib/time";
import { labelFor } from "../lib/labels";

export function Notices() {
  const [data, setData] = React.useState<any>(null);
  const [keyword, setKeyword] = React.useState("");
  const [unreadOnly, setUnreadOnly] = React.useState(false);
  const [error, setError] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [loaded, setLoaded] = React.useState(false);

  async function load(nextUnread = unreadOnly, nextKeyword = keyword) {
    setBusy(true);
    setError("");
    try {
      const args: Record<string, any> = { limit: 50, include_raw: false };
      if (nextUnread) args.unread_only = true;
      if (nextKeyword.trim()) args.keyword = nextKeyword.trim();
      setData((await api.call("list_notices", args)).data);
      setLoaded(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  React.useEffect(() => {
    void load(false, "");
  }, []);

  const rows: any[] = data?.items ?? [];

  return (
    <div className="space-y-5">
      <PageHeader
        title="通知"
        actions={
          <Button size="sm" variant="outline" onClick={() => void load()} disabled={busy}>
            刷新
          </Button>
        }
      />
      <ErrorBanner error={error} />
      <Card>
        <CardHeader className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <CardTitle>通知流</CardTitle>
            {data && <MetaSummary data={data} />}
          </div>
          <form
            className="flex flex-wrap items-center gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              void load(unreadOnly, keyword);
            }}
          >
            <div className="relative min-w-[200px] flex-1">
              <Search className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-muted-foreground" />
              <Input
                value={keyword}
                onChange={(e) => setKeyword(e.target.value)}
                placeholder="按标题或正文关键词筛选（如：考试、实验、调课）"
                className="h-8 pl-8 text-xs"
              />
            </div>
            <Button
              type="button"
              size="sm"
              variant={unreadOnly ? "default" : "outline"}
              disabled={busy}
              onClick={() => {
                const next = !unreadOnly;
                setUnreadOnly(next);
                void load(next, keyword);
              }}
            >
              {unreadOnly ? "仅看未读：开" : "仅看未读"}
            </Button>
            <Button type="submit" size="sm" variant="secondary" disabled={busy}>
              筛选
            </Button>
          </form>
        </CardHeader>
        <CardContent>
          {busy && !data ? (
            <Loading />
          ) : !loaded ? null : rows.length === 0 ? (
            <EmptyState bare title={keyword || unreadOnly ? "没有匹配的通知" : "没有通知"} />
          ) : (
            <div className="divide-y divide-border">
              {rows.map((row, index) => (
                <article key={row.id ?? index} className="py-4 first:pt-1 last:pb-1">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <h2 className="text-[13px] font-medium">{row.title || "无标题"}</h2>
                    <div className="flex items-center gap-2 text-[11px] text-muted-foreground">
                      <Badge variant="secondary" title={row.source_type}>
                        {labelFor("noticeSource", row.source_type || "notice")}
                      </Badge>
                      {row.send_time && <span>{formatBeijing(row.send_time)}</span>}
                    </div>
                  </div>
                  <div className="mt-2 whitespace-pre-wrap break-words text-[12px] leading-5 text-muted-foreground">
                    {row.content || "—"}
                  </div>
                </article>
              ))}
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
