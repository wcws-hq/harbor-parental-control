// Runs the mock API server and the Vite dev server together: npm run dev:mock
import { spawn } from "node:child_process";

const children = [
  spawn(process.execPath, ["mock/server.mjs"], { stdio: "inherit" }),
  spawn("npx", ["vite", "--host", "127.0.0.1"], { stdio: "inherit" }),
];

function stop() {
  for (const child of children) child.kill();
}
process.on("SIGINT", stop);
process.on("SIGTERM", stop);
for (const child of children) child.on("exit", stop);
