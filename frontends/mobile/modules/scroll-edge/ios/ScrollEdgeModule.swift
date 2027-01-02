import ExpoModulesCore

public final class ScrollEdgeModule: Module {
  public func definition() -> ModuleDefinition {
    Name("ReliantScrollEdge")
    View(ScrollEdgeView.self) {}
  }
}

/// Floats over the bottom of the scroll view beside it. UIKit blurs what scrolls
/// under the glass and controls in here, and fades it out below them.
final class ScrollEdgeView: ExpoView {
  private var edge: (any UIInteraction)?

  override func layoutSubviews() {
    super.layoutSubviews()
    attach()
  }

  override func didMoveToWindow() {
    super.didMoveToWindow()
    attach()
  }

  private func attach() {
    guard #available(iOS 26.0, *), window != nil else { return }
    let current = edge as? UIScrollEdgeElementContainerInteraction
    if let scrollView = current?.scrollView, scrollView.window != nil { return }
    guard let scrollView = siblingScrollView() else { return }
    scrollView.bottomEdgeEffect.style = .soft
    if let current {
      current.scrollView = scrollView
      return
    }
    let interaction = UIScrollEdgeElementContainerInteraction()
    interaction.scrollView = scrollView
    interaction.edge = .bottom
    addInteraction(interaction)
    edge = interaction
  }

  /// Nearest first: the rows of a transcript can hold scroll views of their own.
  private func siblingScrollView() -> UIScrollView? {
    var queue = superview?.subviews.filter { $0 !== self } ?? []
    while !queue.isEmpty {
      let view = queue.removeFirst()
      if let scrollView = view as? UIScrollView { return scrollView }
      queue.append(contentsOf: view.subviews)
    }
    return nil
  }
}
