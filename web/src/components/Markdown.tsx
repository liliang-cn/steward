import { useRef, useState } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { Check, Copy } from "lucide-react";

// CodeBlock is a fenced block with a button to copy it.
function CodeBlock({ children }: { children?: React.ReactNode }) {
  const ref = useRef<HTMLPreElement>(null);
  const [copied, setCopied] = useState(false);

  async function copy() {
    const text = (ref.current?.innerText || "").replace(/\n$/, "");
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      // No clipboard without HTTPS: select it, so that the reader can copy it.
      const range = document.createRange();
      if (ref.current) range.selectNodeContents(ref.current);
      const sel = window.getSelection();
      sel?.removeAllRanges();
      sel?.addRange(range);
      return;
    }
    setCopied(true);
    setTimeout(() => setCopied(false), 1500);
  }

  return (
    <div className="relative my-3 rounded-md border border-border bg-secondary/60">
      <pre ref={ref} className="overflow-x-auto py-3 pl-3.5 pr-12 font-mono text-[13px] leading-relaxed [&_code]:bg-transparent [&_code]:p-0 [&_code]:text-[13px]">
        {children}
      </pre>
      <button
        type="button"
        onClick={copy}
        aria-label={copied ? "Copied" : "Copy"}
        className="absolute right-1 top-1 flex h-9 w-9 items-center justify-center rounded text-muted-foreground hover:bg-card hover:text-foreground"
      >
        {copied ? <Check className="h-4 w-4 text-primary" /> : <Copy className="h-4 w-4" />}
      </button>
    </div>
  );
}

// Markdown renders an answer (code blocks, lists, tables, links).
export function Markdown({ children }: { children: string }) {
  return (
    <div className="break-words text-[15px] leading-relaxed [&>*:first-child]:mt-0 [&>*:last-child]:mb-0">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        components={{
          p: ({ children }) => <p className="my-2.5">{children}</p>,
          h1: ({ children }) => <h2 className="mb-2 mt-5 text-lg font-semibold">{children}</h2>,
          h2: ({ children }) => <h2 className="mb-2 mt-5 text-[17px] font-semibold">{children}</h2>,
          h3: ({ children }) => <h3 className="mb-1.5 mt-4 font-semibold">{children}</h3>,
          ul: ({ children }) => <ul className="my-2.5 list-disc space-y-1.5 pl-5">{children}</ul>,
          ol: ({ children }) => <ol className="my-2.5 list-decimal space-y-1.5 pl-5">{children}</ol>,
          li: ({ children }) => <li className="marker:text-muted-foreground">{children}</li>,
          a: ({ children, href }) => (
            <a href={href} target="_blank" rel="noreferrer" className="text-primary underline underline-offset-2">
              {children}
            </a>
          ),
          blockquote: ({ children }) => (
            <blockquote className="my-3 border-l-2 border-input pl-3 text-muted-foreground">{children}</blockquote>
          ),
          hr: () => <hr className="my-4 border-border" />,
          table: ({ children }) => (
            <div className="my-3 overflow-x-auto">
              <table className="w-full border-collapse text-sm">{children}</table>
            </div>
          ),
          th: ({ children }) => <th className="border-b border-input py-1.5 pr-4 text-left font-medium">{children}</th>,
          td: ({ children }) => <td className="border-b border-border py-1.5 pr-4 align-top">{children}</td>,
          pre: ({ children }) => <CodeBlock>{children}</CodeBlock>,
          code: ({ children }) => <code className="rounded bg-secondary px-1 py-0.5 font-mono text-[0.88em]">{children}</code>,
        }}
      >
        {children}
      </ReactMarkdown>
    </div>
  );
}
