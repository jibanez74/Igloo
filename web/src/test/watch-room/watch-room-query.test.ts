import { beforeEach, describe, expect, it, vi } from "vitest";
import { watchRoomQueryOpts } from "@/lib/query-opts";
import { createTestQueryClient } from "../helpers/render";
import { apiFailure, apiSuccess } from "../helpers/api";

const getWatchRoomMock = vi.hoisted(() => vi.fn());
vi.mock("@/lib/api", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  getWatchRoom: (...args: unknown[]) => getWatchRoomMock(...args),
}));

const room = apiSuccess({ room: { id: 7, movie_title: "Arrival" } });

async function refetchWith(cached: unknown, answer: unknown) {
  const client = createTestQueryClient();
  const opts = watchRoomQueryOpts(7);
  client.setQueryData(opts.queryKey, cached as never);
  getWatchRoomMock.mockResolvedValueOnce(answer);
  const result = await client.query({ ...opts, staleTime: 0 });
  expect(getWatchRoomMock).toHaveBeenCalled();
  return result;
}

beforeEach(() => {
  getWatchRoomMock.mockReset();
});

describe("watch room query", () => {
  // Cached as data, a failed refetch tore down the room in progress, and the
  // members updates written into the cache had no room to land in.
  it("keeps the loaded room through a refetch that fails for a moment", async () => {
    const failure = apiFailure("Network error", 500);
    expect(await refetchWith(room, failure)).toEqual(room);
  });

  it("lets the server's 404 or 403 replace the room", async () => {
    const gone = apiFailure("not found", 404);
    expect(await refetchWith(room, gone)).toEqual(gone);
    const refused = apiFailure("access denied", 403);
    expect(await refetchWith(room, refused)).toEqual(refused);
  });

  it("does not bring back a room after it was gone", async () => {
    const refused = apiFailure("access denied", 403);
    const failure = apiFailure("Network error", 500);
    expect(await refetchWith(refused, failure)).toEqual(failure);
  });
});
