import type { ModelRow, ModelsState } from "../api/types";

export type CatalogRow = ModelRow & { displayName?: string };

export const modelKey = (row: Pick<ModelRow, "provider" | "id">) =>
  `${row.provider}/${row.id}`;

/** Preserve names absent from today's catalog when changing a current row. */
export function hiddenFromState(state: ModelsState): string[] {
  return [
    ...new Set([
      ...state.models.filter((row) => !row.visible).map(modelKey),
      ...state.unknownHidden,
    ]),
  ];
}

export interface ModelGroup {
  provider: string;
  allRows: CatalogRow[];
  rows: CatalogRow[];
  allowed: number;
}

/** Counts and bulk scope refer to the provider's full catalog during search. */
export function groupModels(
  models: CatalogRow[],
  hidden: readonly string[],
  query: string,
): ModelGroup[] {
  const hiddenSet = new Set(hidden);
  const byProvider = new Map<string, CatalogRow[]>();
  for (const row of models) {
    const group = byProvider.get(row.provider) ?? [];
    group.push(row);
    byProvider.set(row.provider, group);
  }
  const q = query.trim().toLowerCase();
  return [...byProvider].flatMap(([provider, allRows]) => {
    const rows = allRows.filter(
      (row) =>
        !q ||
        row.id.toLowerCase().includes(q) ||
        row.displayName?.toLowerCase().includes(q),
    );
    return rows.length
      ? [
          {
            provider,
            allRows,
            rows,
            allowed: allRows.filter((row) => !hiddenSet.has(modelKey(row)))
              .length,
          },
        ]
      : [];
  });
}

/** Only the named provider rows change; colliding ids keep their own access. */
export function allowModelRows(
  hidden: readonly string[],
  rows: readonly ModelRow[],
  allowed: boolean,
): string[] {
  const next = new Set(hidden);
  for (const row of rows) {
    if (allowed) next.delete(modelKey(row));
    else next.add(modelKey(row));
  }
  return [...next];
}
