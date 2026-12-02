# syntax=docker/dockerfile:1.7
#
# The PR reviewer's server (server.ts), the Engine dogfood's caller
# (dev-docs/design/engine-dogfood.md). It runs @reliantlabs/engine built from
# this checkout's sdk/ts/engine: the package is not published, and the
# dogfood is meant to exercise the SDK as it is in the repository.
#
# The main context is this directory. Three named contexts bring in the rest,
# declared in deploy/kcl/workloads.k (build_contexts):
#   engine  sdk/ts/engine     the SDK's sources and package.json
#   sdkts   sdk/ts            package.json only (a member of the pnpm workspace)
#   web     frontends/web     the pnpm workspace root: its lockfile installs the SDK's dependencies
# BuildKit sends only the files a COPY names, so frontends/web's node_modules
# never leaves the machine.
#
#   docker buildx build --build-context engine=../.. --build-context sdkts=../../.. \
#     --build-context web=../../../../../frontends/web -t pr-review .

ARG NODE_IMAGE=us-docker.pkg.dev/reliant-nonprod-490701/dockerhub/library/node:24-alpine@sha256:da569d43a16b0fb87cfd57abdbf55e8bf7175a19683ebca4328bbddb68061a4c

FROM ${NODE_IMAGE} AS build
WORKDIR /r

# The SDK's dependencies, exactly as the committed lockfile pins them. The
# paths mirror the repository's, because pnpm-workspace.yaml names its members
# by relative path. corepack runs the pnpm web's packageManager pins (with its
# hash). The filter names @reliantlabs/sdk too: pnpm 12 refuses a frozen
# install filtered to one member while web links another it left out
# ("local dependency @reliantlabs/sdk is outdated").
COPY --from=web package.json pnpm-lock.yaml pnpm-workspace.yaml frontends/web/
COPY --from=web patches frontends/web/patches
COPY --from=sdkts package.json sdk/ts/package.json
COPY --from=engine package.json sdk/ts/engine/package.json
RUN corepack enable pnpm \
 && cd frontends/web \
 && COREPACK_ENABLE_DOWNLOAD_PROMPT=0 pnpm install --frozen-lockfile --ignore-scripts \
      --filter @reliantlabs/engine --filter @reliantlabs/sdk

# The SDK's dist/, as `npm publish` would ship it (scripts/build.mjs).
COPY --from=engine tsconfig.json tsconfig.build.json sdk/ts/engine/
COPY --from=engine scripts sdk/ts/engine/scripts
COPY --from=engine src sdk/ts/engine/src
RUN cd sdk/ts/engine && node scripts/build.mjs

# The server, compiled against that dist the way a user's app would be: the
# package under node_modules, resolved by Node's own rules (nodenext).
WORKDIR /r/app
COPY *.ts pr-review.yaml ./
COPY <<EOF package.json
{ "name": "pr-review", "private": true, "type": "module" }
EOF
COPY <<EOF tsconfig.json
{
  "compilerOptions": {
    "target": "ES2022",
    "lib": ["ES2022", "DOM"],
    "module": "nodenext",
    "moduleResolution": "nodenext",
    "strict": true,
    "skipLibCheck": true,
    "outDir": "dist",
    "rootDir": ".",
    "types": ["node"],
    "typeRoots": ["/r/sdk/ts/engine/node_modules/@types"]
  },
  "include": ["*.ts"]
}
EOF
RUN mkdir -p node_modules/@reliantlabs/engine \
 && cp -r ../sdk/ts/engine/package.json ../sdk/ts/engine/dist node_modules/@reliantlabs/engine/ \
 && cp -rL ../sdk/ts/engine/node_modules/@bufbuild ../sdk/ts/engine/node_modules/@connectrpc node_modules/ \
 && ../sdk/ts/engine/node_modules/typescript/bin/tsc -p tsconfig.json \
 && cp pr-review.yaml dist/

FROM ${NODE_IMAGE}
ENV NODE_ENV=production \
    PORT=8080
WORKDIR /app
COPY --from=build /r/app/package.json ./
COPY --from=build /r/app/node_modules ./node_modules
COPY --from=build /r/app/dist ./
USER node
EXPOSE 8080
# server.ts closes on SIGTERM; node is PID 1 and handles it itself.
CMD ["node", "--enable-source-maps", "server.js"]
