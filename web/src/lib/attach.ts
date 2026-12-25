export const MAX_FILES = 4;

const PICTURE = /^image\/(png|jpeg|webp|gif)$/;
const LONGEST_SIDE = 2000;

export type Attachment = { id: number; file: File; preview?: string };

let id = 0;

// prepare makes a file ready to send. Pictures are drawn again: that makes a phone's
// photo small enough, and leaves out where and when it was taken.
export async function prepare(file: File): Promise<Attachment> {
  if (!file.type.startsWith("image/")) return { id: ++id, file };
  let bitmap: ImageBitmap;
  try {
    bitmap = await createImageBitmap(file);
  } catch {
    throw new Error(`This browser cannot read the picture ${file.name}. Use PNG or JPEG.`);
  }
  const scale = Math.min(1, LONGEST_SIDE / Math.max(bitmap.width, bitmap.height));
  const canvas = document.createElement("canvas");
  canvas.width = Math.max(1, Math.round(bitmap.width * scale));
  canvas.height = Math.max(1, Math.round(bitmap.height * scale));
  const ctx = canvas.getContext("2d")!;
  // Screenshots stay sharp as PNG; everything else becomes a JPEG on white.
  const type = file.type === "image/png" ? "image/png" : "image/jpeg";
  if (type === "image/jpeg") {
    ctx.fillStyle = "#fff";
    ctx.fillRect(0, 0, canvas.width, canvas.height);
  }
  ctx.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
  bitmap.close();
  const draw = (t: string) => new Promise<Blob | null>((done) => canvas.toBlob(done, t, 0.88));
  let blob = await draw(type);
  if (blob && blob.size > 4 << 20) blob = await draw("image/jpeg");
  if (!blob || !PICTURE.test(blob.type)) throw new Error(`The picture ${file.name} could not be prepared.`);
  const out = new File([blob], file.name || "picture", { type: blob.type });
  return { id: ++id, file: out, preview: URL.createObjectURL(out) };
}

export function release(list: Attachment[]) {
  for (const a of list) if (a.preview) URL.revokeObjectURL(a.preview);
}
