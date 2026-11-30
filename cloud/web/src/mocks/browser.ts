// Start de nep-API in de browser (demomodus, VITE_API_MODE=mock).
import { setupWorker } from "msw/browser";
import { handlers } from "./handlers";

export async function startMockApi() {
  const worker = setupWorker(...handlers);
  await worker.start({ onUnhandledFrame: "bypass", quiet: true });
  return worker;
}
