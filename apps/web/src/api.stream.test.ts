import { afterEach, describe, expect, it, vi } from "vitest";
import { streamProgress, type Progress } from "./api";

const enc = new TextEncoder();
const sse = (...chunks: string[]) =>
  new Response(new ReadableStream({ start: (c) => (chunks.forEach((x) => c.enqueue(enc.encode(x))), c.close()) }), { status: 200 });

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("streamProgress", () => {
  it("sends the token in a header, joins split chunks, reconnects, and stops on unsubscribe", async () => {
    vi.useFakeTimers();
    vi.stubGlobal("localStorage", { getItem: (k: string) => (/token/i.test(k) ? "s3cret" : null) });
    const f = vi
      .fn()
      .mockResolvedValueOnce(sse('data: {"job_id":"a"}\n\n: keepalive\n\ndata: {"job', '_id":"b"}\n\ndata: broken\n\n'))
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValue(sse('data: {"job_id":"c"}\n\n'));
    vi.stubGlobal("fetch", f);
    const got: string[] = [];
    const stop = streamProgress((p: Progress) => got.push(p.job_id));
    await vi.advanceTimersByTimeAsync(0);
    expect(got).toEqual(["a", "b"]);
    const [url, init] = f.mock.calls[0];
    expect(url).not.toContain("token");
    expect(init.headers.Authorization).toBe("Bearer s3cret");
    await vi.advanceTimersByTimeAsync(6000);
    expect(got).toEqual(["a", "b", "c"]);
    stop();
    const n = f.mock.calls.length;
    await vi.advanceTimersByTimeAsync(10_000);
    expect(f.mock.calls.length).toBe(n);
  });

  it("does not retry after a 4xx", async () => {
    vi.useFakeTimers();
    const f = vi.fn().mockResolvedValue(new Response("", { status: 403 }));
    vi.stubGlobal("fetch", f);
    streamProgress(() => {});
    await vi.advanceTimersByTimeAsync(10_000);
    expect(f).toHaveBeenCalledTimes(1);
  });
});
