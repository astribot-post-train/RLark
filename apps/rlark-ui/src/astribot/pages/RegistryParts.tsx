import { bilingual } from "../i18n";

export function TagChips({ tags, max }: { tags: string[]; max: number }) {
  const [main, ...aliases] = tags;
  return (
    <span className="registry-tag-previews">
      <code className="registry-tag-chip" title={main}>
        {main}
      </code>
      {aliases.slice(0, max).map((alias) => (
        <code className="registry-tag-chip is-alias" key={alias} title={alias}>
          {alias}
        </code>
      ))}
      {aliases.length > max && (
        <span className="muted registry-more">+{aliases.length - max}</span>
      )}
    </span>
  );
}

export function RegistryPager({
  cursor,
  next,
  loading,
  nextLabel,
  zh,
  onFirst,
  onNext,
}: {
  cursor: string;
  next?: string;
  loading: boolean;
  nextLabel: string;
  zh: boolean;
  onFirst: () => void;
  onNext: (cursor: string) => void;
}) {
  if (!cursor && !next) return null;
  return (
    <div className="registry-pager">
      {cursor && (
        <button className="secondary-button" type="button" onClick={onFirst}>
          {bilingual(zh)("第一页", "First page")}
        </button>
      )}
      {next && (
        <button
          className="secondary-button"
          type="button"
          disabled={loading}
          onClick={() => onNext(next)}
        >
          {nextLabel}
        </button>
      )}
    </div>
  );
}
