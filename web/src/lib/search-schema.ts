/** Reads one URL parameter. Never throws: a bad value gives the fallback. */
type Field<T> = (value: unknown) => T;

type Fields = Record<string, Field<unknown>>;

type OptionalKeys<S extends Fields> = {
  [K in keyof S]: undefined extends ReturnType<S[K]> ? K : never;
}[keyof S];

type Output<S extends Fields> = {
  [K in Exclude<keyof S, OptionalKeys<S>>]: ReturnType<S[K]>;
} & {
  [K in OptionalKeys<S>]?: ReturnType<S[K]>;
} extends infer O
  ? { [K in keyof O]: O[K] }
  : never;

export type SearchOf<Schema extends { types: { output: unknown } }> = Schema["types"]["output"];

/**
 * A route's `validateSearch`: keeps the known parameters and drops the rest.
 * Its own few lines rather than Zod, which every page would load first, the
 * login page included (12 KB).
 */
export function searchSchema<S extends Fields>(fields: S) {
  return {
    parse(search: unknown): Output<S> {
      const given = search as Record<string, unknown>;
      const parsed: Record<string, unknown> = {};
      for (const [key, read] of Object.entries(fields)) {
        const value = read(given[key]);
        if (value !== undefined || key in given) parsed[key] = value;
      }
      return parsed as Output<S>;
    },
    // For the router's types only: a link may leave any parameter out.
    types: {} as { input: Partial<Output<S>>; output: Output<S> },
  };
}

type Check = (value: number) => boolean;

export const isPositiveInt: Check = value => Number.isSafeInteger(value) && value > 0;
export const isIndex: Check = value => Number.isSafeInteger(value) && value >= 0;
export const isPosition: Check = value => Number.isFinite(value) && value >= 0;

/** A number the router has already parsed: `?page="2"` is no page. */
export function numberParam<D>(check: Check, fallback: D): Field<number | D> {
  return value => (typeof value === "number" && check(value) ? value : fallback);
}

/** Also takes the text of a number, as in a link written by hand. */
export function looseNumberParam<D>(check: Check, fallback: D): Field<number | D> {
  return value => {
    if (value === undefined) return fallback;
    try {
      const number = Number(value);
      return check(number) ? number : fallback;
    } catch {
      // The router parses `?season={"toString":0}`, which has no number.
      return fallback;
    }
  };
}

export function choiceParam<const T extends string, const D extends T | undefined>(
  choices: readonly T[],
  fallback: D,
): Field<T | D> {
  return value => choices.find(choice => choice === value) ?? fallback;
}

export function textParam<D extends string | undefined>(
  fallback: D,
  read: (text: string) => string = text => text,
): Field<string | D> {
  return value => (typeof value === "string" ? read(value) : fallback);
}
