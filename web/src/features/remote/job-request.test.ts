import { expect, test } from "bun:test";
import { jobRequest } from "./job-request";

test("same operation can retry and a new base version starts a separate job", () => {
  const original = jobRequest({body:"",key:""}, "version-one");
  expect(original.key).toMatch(/^[a-f0-9]{32}$/);
  expect(jobRequest(original,"version-one")).toBe(original);
  expect(jobRequest(original,"version-two").key).not.toBe(original.key);
});
