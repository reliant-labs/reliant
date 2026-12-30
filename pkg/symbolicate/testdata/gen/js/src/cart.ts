export class Cart {
  private items: number[] = [];

  add(price: number): void {
    this.items.push(price);
  }

  checkout(discount: number): number {
    const total = this.items.reduce((sum, p) => sum + p, 0);
    if (total < discount) {
      throw new Error("discount larger than the cart");
    }
    return total - discount;
  }
}
