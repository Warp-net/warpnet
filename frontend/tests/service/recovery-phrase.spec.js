/* SPDX-License-Identifier: AGPL-3.0-or-later */
import { describe, it, expect, vi, afterEach } from "vitest";
import { warpnetService, stopRefreshNotifications } from "@/service/service";

describe("recovery phrase requests", () => {
  afterEach(() => {
    stopRefreshNotifications();
    vi.restoreAllMocks();
  });

  it("asks for the phrase with the login and the password, nothing else", async () => {
    const send = vi.spyOn(warpnetService, "sendToNode").mockResolvedValue({ phrase: "twenty four words" });

    await expect(warpnetService.getRecoveryPhrase("alice", "Right1234$")).resolves.toEqual({ phrase: "twenty four words", isOnlyForThisDevice: false, isSimpleNodeId: false });
    expect(send).toHaveBeenCalledTimes(1);
    expect(send.mock.calls[0][0].path).toBe("/private/get/settings/recovery/0.0.0");
    expect(send.mock.calls[0][0].body).toEqual({ login: "alice", password: "Right1234$" });
  });

  it.each([
    ["no answer", undefined, "Failed to get the recovery phrase"],
    ["null", null, "Failed to get the recovery phrase"],
    ["an error code", { code: 500, message: "wrong username or password" }, "wrong username or password"],
    ["an error code without a message", { code: 500 }, "Failed to get the recovery phrase"],
    ["an empty phrase", { phrase: "" }, "Failed to get the recovery phrase"],
    ["something else", { words: ["a"] }, "Failed to get the recovery phrase"],
  ])("refuses %s instead of showing an empty phrase", async (_, resp, message) => {
    vi.spyOn(warpnetService, "sendToNode").mockResolvedValue(resp);
    await expect(warpnetService.getRecoveryPhrase("alice", "Right1234$")).rejects.toThrow(message);
  });

  it("searches with no user and restores the picked one", async () => {
    const send = vi.spyOn(warpnetService, "sendToNode").mockResolvedValue({});
    await warpnetService.restoreAccount();
    await warpnetService.restoreAccount("user");
    await warpnetService.restoreAccount("user", { isUnsignedAllowed: true, isOldAccount: true });
    expect(send.mock.calls.map(([request]) => request.body)).toEqual([
      { is_old_account: false },
      { user_id: "user", is_unsigned_allowed: false, is_old_account: false },
      { user_id: "user", is_unsigned_allowed: true, is_old_account: true },
    ]);
  });

  it("sends a reset with the new pair and leaves the change fields out", async () => {
    const send = vi.spyOn(warpnetService, "sendToNode").mockResolvedValue({ code: 500, message: "stop here" });

    await expect(
      warpnetService.signInUser({ recoveryPhrase: "old words", username: "carol", password: "N3w!pass" })
    ).rejects.toThrow("stop here");
    const body = JSON.parse(JSON.stringify(send.mock.calls[0][0].body));
    expect(body).toEqual({ username: "carol", password: "N3w!pass", recovery_phrase: "old words" });
  });

  it("sends a change with the current pair and the new one", async () => {
    const send = vi.spyOn(warpnetService, "sendToNode").mockResolvedValue({ code: 500, message: "stop here" });

    await expect(
      warpnetService.signInUser({ username: "alice", password: "Old!pass1", newLogin: "carol", newPassword: "N3w!pass" })
    ).rejects.toThrow("stop here");
    const body = JSON.parse(JSON.stringify(send.mock.calls[0][0].body));
    expect(body).toEqual({ username: "alice", password: "Old!pass1", new_login: "carol", new_password: "N3w!pass" });
  });
});
