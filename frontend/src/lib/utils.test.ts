import { test } from "vitest";
import assert from "node:assert";
import { incrementId } from "./utils";

test("incrementId counts up and keeps leading zeros", () => {
  assert.equal(incrementId("imsi-208930000000009"), "imsi-208930000000010");
  assert.equal(incrementId("imsi-001010000000001"), "imsi-001010000000002");
  assert.equal(incrementId("msisdn-0900000099"), "msisdn-0900000100");
  assert.equal(incrementId("msisdn-"), "msisdn-");
});
