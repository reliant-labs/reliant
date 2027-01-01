// Scaffolded by forge. Yours to own — forge will not overwrite this file.
// Keep tests outside app/: Expo Router treats files there as routes.
const expo = require("jest-expo/jest-preset");

// Generated hooks use ESM runtime/Connect modules. @connectrpc/connect itself
// is NOT listed: it ships CJS, and Babel-transforming it makes ConnectError a
// class the runtime's ConnectClientError cannot extend ("Cannot call a class as
// a function"), which breaks every error path a test exercises.
// Extend Expo's exceptions,
// rather than replacing its native transforms (or transforming all dependencies).
// pnpm's outer .pnpm directory is a container: the inner node_modules segment
// still checks the actual package against Expo's and these exceptions.
const esmPackages = "@reliantlabs/app-core/|@reliantlabs/forge-web-runtime/|@connectrpc/connect-web/|@bufbuild/protobuf/";
const transformIgnorePatterns = expo.transformIgnorePatterns.map((pattern) =>
  pattern.replace("/node_modules/(?!", `/node_modules/(?!\\.pnpm/|${esmPackages}|`),
);

// Jest appends a project's setupFiles to the preset's (React Native's and
// Expo's own, which keep running first), so list only this app's: the
// expo/fetch -> globalThis.fetch mapping that lets tests stub the network.
module.exports = {
  preset: "jest-expo",
  setupFiles: ["<rootDir>/tests/setup/expo-fetch.ts"],
  // jest-expo promotes TS paths to runtime mappings. Do not execute the
  // declaration files used to typecheck the sibling SDK source.
  moduleNameMapper: {
    // SDK source lives outside this frontend and needs the mobile runtime.
    "^@babel/runtime/(.*)$": `${require.resolve("@babel/runtime/package.json").replace(/package\.json$/, "")}$1`,
    "^#gen/(.*)\\.js$": "<rootDir>/src/gen/$1",
    "^@reliantlabs/forge-web-runtime/interceptors$": require.resolve(
      "@reliantlabs/forge-web-runtime/interceptors",
    ),
    "^@bufbuild/protobuf/wire$": require.resolve("@bufbuild/protobuf/wire"),
    // The parity test imports web descriptors by source path. Load their
    // runtime helpers from mobile even when web has no node_modules.
    "^@bufbuild/protobuf/codegenv2$": require.resolve("@bufbuild/protobuf/codegenv2"),
    "^@bufbuild/protobuf/wkt$": require.resolve("@bufbuild/protobuf/wkt"),
    // Generated TypeScript uses Node ESM specifiers, including inside gen/.
    "^(\\.{1,2}/.*)\\.js$": "$1",
  },
  transformIgnorePatterns,
  testMatch: ["<rootDir>/tests/**/*.test.[jt]s?(x)"],
  watch: false,
  maxWorkers: 2,
};
