# Chat and worktree wire parity

These fixtures cover the selected list request and response fields used by the
mobile workspace and new-chat screens. They are not a full schema comparison.
The mobile Jest test and the web Vitest test each use their own generated
schemas and protobuf runtime: each decodes the fixture and checks the fields,
and encodes those fields and checks the exact bytes. Run **both** to establish
compatibility in both directions:

```sh
(cd frontends/mobile && pnpm exec jest --runInBand tests/descriptor-wire-parity.test.ts)
(cd frontends/web && pnpm exec vitest run src/test/descriptor-wire-parity/descriptor-wire-parity.test.ts)
```

The mobile test reads only the checked-in JSON from the web tree, so it does
not need web dependencies installed. The field values deliberately appear in
both tests: changing a contract requires reviewing both sides and the bytes,
not silently sharing an implementation. For an intentional wire change,
update the fixtures and both tests together; do not update the fixtures merely
to make one failing side pass.
