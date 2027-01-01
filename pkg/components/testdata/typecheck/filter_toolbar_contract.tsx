// The filter toolbar's public type contract, checked by `tsc` in
// TestComponentTypeContracts (library_type_contract_test.go). Every
// `@ts-expect-error` below is a misuse the type must REJECT.
import React from "react";

import FilterBarDefault, {
  FilterBar,
  FilterChip,
  FilterMenu,
  FilterMultiMenu,
  FilterSearch,
  filterChipClass,
  type FilterBarProps,
  type FilterChipProps,
  type FilterMenuOption,
  type FilterMenuProps,
  type FilterMultiMenuProps,
  type FilterSearchProps,
} from "./filter_toolbar";

const options: FilterMenuOption[] = [
  { value: "promote", label: "Promoted", count: 6 },
  { value: "rollback", label: "Rolled back" },
];

const VERBS = ["promote"] as const;

export function Accepted() {
  const [q, setQ] = React.useState("");
  const [kind, setKind] = React.useState<string | undefined>(undefined);
  const [verbs, setVerbs] = React.useState<string[]>([]);
  const chip: string = filterChipClass(true);
  // Every props type is exported, so a wrapper can forward them.
  const search: FilterSearchProps = { value: q, onChange: setQ, placeholder: "Search" };
  const toggle: FilterChipProps = { on: false, onClick: () => undefined, children: "All" };
  const pickOne: FilterMenuProps = { label: "Kind", options, onChange: setKind };
  const pickAny: FilterMultiMenuProps = {
    label: "Action",
    values: verbs,
    options,
    onChange: setVerbs,
  };
  const bar: FilterBarProps = { label: "Wrapped", children: null };
  return (
    <FilterBar
      label="Filter services"
      active={2}
      onClear={() => setVerbs([])}
      trailing={<span>Group by</span>}
      className="mb-2"
      testId="bar"
    >
      <FilterSearch
        value={q}
        onChange={setQ}
        placeholder="Filter services"
        label="Search services"
        testId="q"
        className="w-64"
      />
      <FilterChip
        on
        onClick={() => undefined}
        count={2}
        title="Rows that need attention"
        testId="attention"
      >
        Needs attention
      </FilterChip>
      <FilterMenu
        label="Kind"
        value={kind}
        options={options}
        onChange={setKind}
        note="Showing the top 100"
        testId="kind"
      />
      <FilterMultiMenu
        label="Action"
        values={verbs}
        options={options}
        onChange={setVerbs}
        note={<em>Top 100</em>}
        testId="verb"
      />
      {/* values is readonly: a const tuple is accepted as is. */}
      <FilterMultiMenu label="Action" values={VERBS} options={options} onChange={setVerbs} />
      <button type="button" className={chip}>
        Custom
      </button>
      <FilterSearch {...search} />
      <FilterChip {...toggle} />
      <FilterMenu {...pickOne} />
      <FilterMultiMenu {...pickAny} />
      <FilterBarDefault {...bar} />
    </FilterBar>
  );
}

const setNothing = () => undefined;

export function Rejected() {
  return (
    <>
      {/* @ts-expect-error label is required: it names the group */}
      <FilterBar>{null}</FilterBar>
      {/* @ts-expect-error a pick-one menu's onChange receives one value, not a list */}
      <FilterMenu label="Kind" options={options} onChange={(value: string[]) => value} />
      {/* @ts-expect-error a pick-any menu takes values, not value */}
      <FilterMultiMenu label="Action" value="promote" options={options} onChange={setNothing} />
      {/* @ts-expect-error a chip's state is on, a boolean */}
      <FilterChip on="yes" onClick={() => undefined}>
        All
      </FilterChip>
    </>
  );
}
