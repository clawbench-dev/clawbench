import { common } from '@kit.AbilityKit';
import { camera } from '@kit.CameraKit';
import { image } from '@kit.ImageKit';
import { BusinessError } from '@kit.BasicServicesKit';
import { hilog } from '@kit.PerformanceAnalysisKit';

// Used when the system camera picker cannot launch. The calling page owns
// permission and the lifetime of the pending file-selector request.
@Component
export struct PhotoCaptureView {
  english: boolean = false;
  finish: (data?: ArrayBuffer) => void = () => {};
  @State private ready: boolean = false;
  @State private failed: boolean = false;
  private surface: XComponentController = new XComponentController();
  private session?: camera.PhotoSession | camera.CaptureSession;
  private input?: camera.CameraInput;
  private preview?: camera.PreviewOutput;
  private output?: camera.PhotoOutput;
  private opening?: Promise<void>;
  private closed: boolean = false;

  private async open(): Promise<void> {
    try {
      const context = this.getUIContext().getHostContext() as common.UIAbilityContext;
      const manager = camera.getCameraManager(context);
      const devices = manager.getSupportedCameras();
      const device = devices.find((candidate) => candidate.cameraPosition === camera.CameraPosition.CAMERA_POSITION_BACK) || devices[0];
      const mode = camera.SceneMode.NORMAL_PHOTO;
      // Some cameras expose their basic stream profiles without a scene mode.
      let caps = manager.getSupportedOutputCapability(device, mode);
      const basic = !caps.previewProfiles.length || !caps.photoProfiles.length;
      if (basic) caps = manager.getSupportedOutputCapability(device);
      const jpeg = caps.photoProfiles.find((profile) => profile.format === camera.CameraFormat.CAMERA_FORMAT_JPEG);
      const preview = caps.previewProfiles.find((profile) => jpeg && profile.size.width === jpeg.size.width &&
        profile.size.height === jpeg.size.height) || caps.previewProfiles[0];
      this.input = manager.createCameraInput(device);
      await this.input.open();
      if (this.closed) return;
      const surfaceId = this.surface.getXComponentSurfaceId();
      if (!preview) throw new Error('Missing preview profile');
      this.session = basic || !jpeg ? manager.createCaptureSession() : manager.createSession<camera.PhotoSession>(mode);
      this.preview = manager.createPreviewOutput(preview, surfaceId);
      this.session.beginConfig();
      this.session.addInput(this.input);
      this.session.addOutput(this.preview);
      if (jpeg) {
        this.output = manager.createPhotoOutput(jpeg);
        this.output.on('photoAvailable', (err: BusinessError, photo: camera.Photo) => {
          void this.receive(err, photo);
        });
        this.session.addOutput(this.output);
      }
      await this.session.commitConfig();
      if (this.closed) return;
      await this.session.start();
      this.ready = !this.closed;
    } catch (error) {
      hilog.warn(0x0001, 'ClawBenchPicker', 'Cannot start photo capture: %{public}s', (error as Error).message);
      this.failed = true;
    }
  }

  private async receive(error: BusinessError, photo: camera.Photo): Promise<void> {
    try {
      if (error || !photo) throw new Error('Capture failed');
      if (this.closed) return;
      const jpeg = await photo.main.getComponent(image.ComponentType.JPEG);
      if (!this.closed) this.finish(jpeg.byteBuffer.slice(0));
    } catch (_) {
      this.failed = true;
    } finally {
      if (photo) await photo.release().catch(() => {});
    }
  }

  private async shoot(): Promise<void> {
    if (!this.ready) return;
    this.ready = false;
    try {
      if (this.output) {
        await this.output.capture();
        return;
      }
      // RGB-only cameras expose a preview stream without a JPEG photo output.
      // Encode just that camera surface when the user presses the shutter.
      const pixels = await image.createPixelMapFromSurfaceWithTransformation(this.surface.getXComponentSurfaceId(), true);
      const packer = image.createImagePacker();
      try {
        const jpeg = await packer.packToData(pixels, { format: 'image/jpeg', quality: 92 });
        if (!this.closed) this.finish(jpeg);
      } finally {
        await pixels.release();
        await packer.release();
      }
    } catch (error) {
      hilog.warn(0x0001, 'ClawBenchPicker', 'Photo capture failed: %{public}s', (error as Error).message);
      this.failed = true;
    }
  }

  aboutToDisappear(): void {
    this.closed = true;
    void this.release();
  }

  private async release(): Promise<void> {
    await this.opening;
    const session = this.session;
    const preview = this.preview;
    const output = this.output;
    const input = this.input;
    // Detach first so a second aboutToDisappear (or a late open() resolving
    // after this point) cannot re-create or double-release the same objects.
    this.session = undefined;
    this.preview = undefined;
    this.output = undefined;
    this.input = undefined;
    await session?.stop().catch(() => {});
    await preview?.release().catch(() => {});
    await output?.release().catch(() => {});
    await input?.close().catch(() => {});
    await session?.release().catch(() => {});
  }

  build() {
    Column({ space: 12 }) {
      XComponent({ id: 'attachmentCamera', type: XComponentType.SURFACE, controller: this.surface })
        .width('100%').layoutWeight(1)
        .onLoad(() => { this.opening = this.open(); })
      if (this.failed) {
        Text(this.english ? 'Camera unavailable' : '无法使用相机').fontColor(Color.White)
      }
      Row({ space: 24 }) {
        Button(this.english ? 'Cancel' : '取消').onClick(() => this.finish())
        Button(this.english ? 'Take photo' : '拍照').enabled(this.ready && !this.failed).onClick(() => { void this.shoot(); })
      }.margin({ bottom: 16 })
    }.width('100%').height('100%').backgroundColor(Color.Black)
  }
}
