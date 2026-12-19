// Laag tussen de app en Web Bluetooth. De rest van de app praat alleen met BleLink, zodat de tests en
// de demomodus een nagebootste slingbag kunnen gebruiken.
import { CHARACTERISTICS, NAME_PREFIX, SERVICE_UUID, type CharacteristicName } from "./protocol";

export interface BleLink {
  /** Naam van het apparaat, bijvoorbeeld Slingbag-3F2A. */
  readonly name: string;
  read(name: CharacteristicName): Promise<Uint8Array>;
  /** Schrijft altijd met antwoord (8.4) en wacht op de bevestiging. */
  write(name: CharacteristicName, value: Uint8Array): Promise<void>;
  /** Abonneert op notify; geeft een functie terug om te stoppen. */
  subscribe(name: CharacteristicName, onValue: (value: Uint8Array) => void): Promise<() => void>;
  onDisconnect(listener: () => void): () => void;
  disconnect(): void;
}

function toBytes(view: DataView): Uint8Array {
  return new Uint8Array(view.buffer.slice(view.byteOffset, view.byteOffset + view.byteLength));
}

/** Echte verbinding via navigator.bluetooth (Chrome en Edge op Android en desktop). */
export class WebBluetoothLink implements BleLink {
  private readonly chars = new Map<CharacteristicName, BluetoothRemoteGATTCharacteristic>();
  private readonly listeners = new Set<() => void>();

  private constructor(
    private readonly device: BluetoothDevice,
    private readonly service: BluetoothRemoteGATTService,
  ) {
    device.addEventListener("gattserverdisconnected", () => {
      for (const listener of this.listeners) listener();
    });
  }

  get name(): string {
    return this.device.name ?? "Slingbag";
  }

  /** Opent het systeemvenster om een slingbag te kiezen en maakt verbinding. */
  static async request(bluetooth: Bluetooth = navigator.bluetooth): Promise<WebBluetoothLink> {
    const device = await bluetooth.requestDevice({
      filters: [{ services: [SERVICE_UUID] }, { namePrefix: NAME_PREFIX }],
      optionalServices: [SERVICE_UUID],
    });
    if (!device.gatt) throw new Error("Dit apparaat heeft geen GATT-server.");
    const server = await device.gatt.connect();
    const service = await server.getPrimaryService(SERVICE_UUID);
    return new WebBluetoothLink(device, service);
  }

  private async characteristic(name: CharacteristicName): Promise<BluetoothRemoteGATTCharacteristic> {
    let char = this.chars.get(name);
    if (!char) {
      char = await this.service.getCharacteristic(CHARACTERISTICS[name]);
      this.chars.set(name, char);
    }
    return char;
  }

  async read(name: CharacteristicName): Promise<Uint8Array> {
    const char = await this.characteristic(name);
    return toBytes(await char.readValue());
  }

  async write(name: CharacteristicName, value: Uint8Array): Promise<void> {
    const char = await this.characteristic(name);
    // Kopie in een eigen ArrayBuffer: Web Bluetooth accepteert geen gedeelde of te grote buffers.
    await char.writeValueWithResponse(value.slice().buffer as ArrayBuffer);
  }

  async subscribe(name: CharacteristicName, onValue: (value: Uint8Array) => void): Promise<() => void> {
    const char = await this.characteristic(name);
    const handler = (event: Event) => {
      const target = event.target as BluetoothRemoteGATTCharacteristic;
      if (target.value) onValue(toBytes(target.value));
    };
    char.addEventListener("characteristicvaluechanged", handler);
    await char.startNotifications();
    return () => {
      char.removeEventListener("characteristicvaluechanged", handler);
      char.stopNotifications().catch(() => undefined);
    };
  }

  onDisconnect(listener: () => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  disconnect(): void {
    this.device.gatt?.disconnect();
  }
}
