import { highlightCode } from "@/lib/markdown";

export default function HighlightedSource({ content, language }: { content: string; language: string }) {
  return (
    <div className="prose message-prose min-h-0 max-w-none flex-1 overflow-auto rounded-lg border border-border/75 bg-background/60">
      <div className="markdown-code-block m-0 rounded-none border-0">
        <div className="markdown-code-header">
          <span className="markdown-code-language">{language}</span>
        </div>
        <pre className="min-h-full"><code dangerouslySetInnerHTML={{ __html: highlightCode(content, language) }} /></pre>
      </div>
    </div>
  );
}
