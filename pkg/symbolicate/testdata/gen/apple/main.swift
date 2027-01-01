struct Cart {
    var items: [Int] = []

    @inline(__always)
    func total() -> Int {
        var sum = 0
        for item in items { sum &+= item }
        return sum
    }

    @inline(never)
    func checkout(discount: Int) -> Int {
        let t = total()
        if t < discount { fatalError("discount larger than the cart") }
        return t - discount
    }
}

final class Store {
    @inline(never)
    func buy(_ n: Int) -> Int {
        let cart = Cart(items: Array(repeating: n, count: 3))
        return cart.checkout(discount: Int(CommandLine.arguments.count) * 100)
    }
}

print(Store().buy(Int(CommandLine.arguments.count)))
