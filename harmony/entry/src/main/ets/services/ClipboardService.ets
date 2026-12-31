import { abilityAccessCtrl, common } from '@kit.AbilityKit';
import { pasteboard } from '@kit.BasicServicesKit';
import { fileIo } from '@kit.CoreFileKit';
import { image } from '@kit.ImageKit';
import { util } from '@kit.ArkTS';

/** Matches the workbench channel, which refuses larger messages in either direction. */
const MAX_IMAGE_BASE64: number = 12 * 1024 * 1024 - 1024;

export class ClipboardService {
  private context: common.UIAbilityContext;

  constructor(context: common.UIAbilityContext) {
    this.context = context;
  }

  private async permittedData(isCurrent: () => boolean): Promise<pasteboard.PasteData> {
    const result = await abilityAccessCtrl.createAtManager().requestPermissionsFromUser(
      this.context, ['ohos.permission.READ_PASTEBOARD']);
    if (!isCurrent() || result.authResults[0] !== abilityAccessCtrl.GrantStatus.PERMISSION_GRANTED) {
      throw new Error('Clipboard permission was not granted');
    }
    const data = await pasteboard.getSystemPasteboard().getData();
    if (!isCurrent()) {
      throw new Error('Page closed');
    }
    return data;
  }

  async read(isCurrent: () => boolean): Promise<string> {
    const data = await this.permittedData(isCurrent);
    return data.getPrimaryText().slice(0, 1024 * 1024);
  }

  async write(text: string): Promise<void> {
    if (typeof text !== 'string' || text.length > 1024 * 1024) {
      throw new Error('Clipboard text is too large');
    }
    await pasteboard.getSystemPasteboard().setData(pasteboard.createPlainTextData(text));
  }

  /** Base64 PNG of the image on the clipboard, or '' when it holds none. */
  async readImage(isCurrent: () => boolean): Promise<string> {
    const data = await this.permittedData(isCurrent);
    let pixels: image.PixelMap | undefined;
    if (data.hasType(pasteboard.MIMETYPE_PIXELMAP)) {
      pixels = data.getPrimaryPixelMap();
    } else {
      // Gallery and file managers copy a file reference instead of pixels.
      const uri = data.getPrimaryUri();
      if (uri) pixels = await this.decodeFile(uri);
    }
    if (!pixels) return '';
    const packer = image.createImagePacker();
    try {
      const png = await packer.packToData(pixels, { format: 'image/png', quality: 100 });
      if (!isCurrent()) throw new Error('Page closed');
      const encoded = new util.Base64Helper().encodeToStringSync(new Uint8Array(png));
      if (encoded.length > MAX_IMAGE_BASE64) throw new Error('Clipboard image is too large');
      return encoded;
    } finally {
      await packer.release();
      await pixels.release();
    }
  }

  private async decodeFile(uri: string): Promise<image.PixelMap | undefined> {
    let file: fileIo.File | undefined;
    let source: image.ImageSource | undefined;
    try {
      file = await fileIo.open(uri, fileIo.OpenMode.READ_ONLY);
      source = image.createImageSource(file.fd);
      return await source.createPixelMap();
    } catch (_) {
      // The reference is not an image, or its owner withdrew access.
      return undefined;
    } finally {
      await source?.release();
      if (file) await fileIo.close(file);
    }
  }

  async writeImage(base64: string): Promise<void> {
    if (typeof base64 !== 'string' || !base64 || base64.length > MAX_IMAGE_BASE64) {
      throw new Error('Clipboard image is empty or too large');
    }
    const bytes = new util.Base64Helper().decodeSync(base64);
    const source = image.createImageSource(bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength));
    try {
      const pixels = await source.createPixelMap();
      try {
        await pasteboard.getSystemPasteboard().setData(
          pasteboard.createData(pasteboard.MIMETYPE_PIXELMAP, pixels));
      } finally {
        await pixels.release();
      }
    } finally {
      await source.release();
    }
  }
}
